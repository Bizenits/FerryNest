package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Registration policies.
const (
	RegInvite = "invite" // only with an invite link (default)
	RegOpen   = "open"   // anyone who can reach the hub
	RegClosed = "closed" // nobody
)

// Membership status / modes.
const (
	MemberInvited = "invited"
	MemberJoined  = "joined"

	ModeSendReceive = "sendreceive"
	ModeSendOnly    = "sendonly"
	ModeReceiveOnly = "receiveonly"
)

type Settings struct {
	HubName      string    `json:"hubName"`
	Registration string    `json:"registration"`
	RelayToken   string    `json:"relayToken"`
	AllowPublic  bool      `json:"allowPublic"` // let clients also use the public Syncthing network
	CreatedAt    time.Time `json:"createdAt"`
	AccessSettings
}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"passwordHash"`
	IsAdmin      bool      `json:"isAdmin"`
	CreatedAt    time.Time `json:"createdAt"`
	SSOIdentity
}

// DeviceStatus is reported by the client in heartbeats and relayed to its peers.
type DeviceStatus struct {
	Spaces      map[string]SpaceStatus `json:"spaces,omitempty"` // by folderId
	Connections map[string]string      `json:"connections,omitempty"`
	UpRate      int64                  `json:"upRate"`
	DownRate    int64                  `json:"downRate"`
	// Endpoints are the addresses this computer can be reached on directly
	// (LAN and VPN/overlay interfaces), so peers can measure every path.
	Endpoints []Endpoint `json:"endpoints,omitempty"`
}

// Endpoint is one direct network path to a device.
type Endpoint struct {
	Kind  string `json:"kind"`  // lan | vpn
	Label string `json:"label"` // e.g. "Wi-Fi", "Tailscale"
	Addr  string `json:"addr"`  // ip:port of the sync engine
}

type SpaceStatus struct {
	State       string  `json:"state"`
	Completion  float64 `json:"completion"`
	GlobalBytes int64   `json:"globalBytes"`
	NeedBytes   int64   `json:"needBytes"`
	GlobalFiles int64   `json:"globalFiles"`
	Errors      int     `json:"errors"`
	// Content digest of the space on that computer (see internal/manifest:
	// a hash over paths, sizes and file hashes, never names in clear) and
	// when it was computed. Relayed to the account's other computers so an
	// agent can verify they have exactly the same content. Older clients
	// leave these empty; older hubs drop them.
	Digest      string    `json:"digest,omitempty"`
	DigestAt    time.Time `json:"digestAt,omitzero"`
	DigestFiles int64     `json:"digestFiles,omitempty"`
}

type Device struct {
	ID            string       `json:"id"`
	UserID        string       `json:"userId"`
	DeviceID      string       `json:"deviceId"`
	Name          string       `json:"name"`
	Platform      string       `json:"platform"`
	ClientVersion string       `json:"clientVersion"`
	AutoJoin      bool         `json:"autoJoin"`
	CreatedAt     time.Time    `json:"createdAt"`
	LastSeen      time.Time    `json:"lastSeen"`
	LastAddr      string       `json:"lastAddr"`
	Status        DeviceStatus `json:"status"`
	// Agent is set for devices that joined with a scoped agent link
	// (see agentlinks.go): limited to some spaces, removed at expiry.
	Agent   *AgentScope `json:"agent,omitempty"`
	Pending bool        `json:"pending,omitempty"` // waiting for admin approval (admission.go)
	// Trust between computers (trust.go). Unconfirmed: joined while another
	// computer that asks for confirmation existed, and nobody confirmed it
	// yet. Confirms: its client asks before it syncs with a new computer.
	Trust       TrustInfo `json:"trust,omitzero"`
	Unconfirmed bool      `json:"unconfirmed,omitempty"`
	Confirms    bool      `json:"confirms,omitempty"`
}

type IgnoreSpec struct {
	Templates []string `json:"templates"`
	Custom    string   `json:"custom"`
}

type Member struct {
	DeviceID  string    `json:"deviceId"` // Device.ID (hub row id)
	Status    string    `json:"status"`
	Mode      string    `json:"mode"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type Space struct {
	ID             string     `json:"id"`
	UserID         string     `json:"userId"`
	FolderID       string     `json:"folderId"`
	Name           string     `json:"name"`
	Ignore         IgnoreSpec `json:"ignore"`
	VersioningDays int        `json:"versioningDays"`
	CreatedBy      string     `json:"createdBy"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	Members        []*Member  `json:"members"`
	// SourceID is the Syncthing folder ID a space was migrated from, so
	// other computers that had the same folder take it over in place.
	SourceID string `json:"sourceId,omitempty"`
	// Lease is the current write lease (see leases.go).
	Lease *Lease `json:"lease,omitempty"`
}

type Token struct {
	Hash      string    `json:"hash"`
	UserID    string    `json:"userId"`
	DeviceID  string    `json:"deviceId,omitempty"` // empty = web session
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// JoinCode lets a new computer join an existing account with one link.
type JoinCode struct {
	Code      string    `json:"code"`
	UserID    string    `json:"userId"`
	Uses      int       `json:"uses"`
	MaxUses   int       `json:"maxUses"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedAt time.Time `json:"createdAt"`
}

// Invite lets a new person create an account.
type Invite struct {
	Code      string    `json:"code"`
	CreatedBy string    `json:"createdBy"`
	Note      string    `json:"note"`
	UsedBy    string    `json:"usedBy,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedAt time.Time `json:"createdAt"`
}

type data struct {
	Version   int               `json:"version"`
	Rev       uint64            `json:"rev"`
	UserRev   map[string]uint64 `json:"userRev"`
	Settings  Settings          `json:"settings"`
	Ports     *Ports            `json:"ports,omitempty"`
	Users     []*User           `json:"users"`
	Devices   []*Device         `json:"devices"`
	Spaces    []*Space          `json:"spaces"`
	Tokens    []*Token          `json:"tokens"`
	JoinCodes []*JoinCode       `json:"joinCodes"`
	Invites   []*Invite         `json:"invites"`
	PairCodes []*PairCode       `json:"pairCodes"`

	// scoped links for agent devices (see agentlinks.go)
	AgentLinks []*AgentLink `json:"agentLinks,omitempty"`
	agentData
}

// Store is a small JSON-file backed database. All access goes through
// Read/Write which hold the lock; Write persists atomically and wakes
// long-polling clients.
type Store struct {
	path string
	mu   sync.RWMutex
	d    *data

	notifyMu sync.Mutex
	notify   chan struct{}

	dirtyStatus bool
}

var ErrNotFound = errors.New("not found")

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, notify: make(chan struct{})}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.d = &data{Version: 1}
	case err != nil:
		return nil, err
	default:
		s.d = &data{}
		if err := json.Unmarshal(b, s.d); err != nil {
			return nil, err
		}
	}
	if s.d.UserRev == nil {
		s.d.UserRev = map[string]uint64{}
	}
	st := &s.d.Settings
	if st.Registration == "" {
		st.Registration = RegInvite
	}
	if st.HubName == "" || st.HubName == "FoldFerry" || st.HubName == "OpenSync" { // default name of earlier versions
		st.HubName = "FerryNest"
	}
	if st.RelayToken == "" {
		st.RelayToken = RandomString(24)
	}
	if st.CreatedAt.IsZero() {
		st.CreatedAt = time.Now()
	}
	return s, s.save()
}

// Ports are the default ports a hub was set up with. They are kept with
// its data so that later versions with other defaults do not move a server
// that computers and firewalls already know.
type Ports struct {
	Web   int `json:"web"`
	Disco int `json:"disco"`
	Relay int `json:"relay"`
	Stun  int `json:"stun"` // UDP; the next port is used too
}

// SetPorts remembers the hub's default ports.
func (s *Store) SetPorts(p Ports) error {
	same := false
	s.Read(func(d *data) { same = d.Ports != nil && *d.Ports == p })
	if same {
		return nil
	}
	return s.Write(func(d *data) ([]string, error) { d.Ports = &p; return nil, nil })
}

// Read runs fn with a read lock.
func (s *Store) Read(fn func(d *data)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.d)
}

// Write runs fn with the write lock; if fn returns nil the data is saved and
// the revision of each user in bump is incremented.
func (s *Store) Write(fn func(d *data) (bump []string, err error)) error {
	s.mu.Lock()
	bump, err := fn(s.d)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if len(bump) > 0 {
		s.d.Rev++
		for _, u := range bump {
			s.d.UserRev[u] = s.d.Rev
		}
	}
	err = s.save()
	s.mu.Unlock()
	if len(bump) > 0 {
		s.wake()
	}
	return err
}

// UpdateStatus updates volatile status fields without forcing a disk write
// on every heartbeat (flushed periodically by FlushLoop).
func (s *Store) UpdateStatus(fn func(d *data)) {
	s.mu.Lock()
	fn(s.d)
	s.dirtyStatus = true
	s.mu.Unlock()
}

func (s *Store) FlushLoop(stop <-chan struct{}) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			s.mu.Lock()
			_ = s.save()
			s.mu.Unlock()
			return
		case <-t.C:
			s.mu.Lock()
			if s.dirtyStatus {
				_ = s.save()
				s.dirtyStatus = false
			}
			s.mu.Unlock()
		}
	}
}

func (s *Store) wake() {
	s.notifyMu.Lock()
	close(s.notify)
	s.notify = make(chan struct{})
	s.notifyMu.Unlock()
}

// Changed returns a channel closed on the next revision bump.
func (s *Store) Changed() <-chan struct{} {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	return s.notify
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// ---- helpers on data (caller holds lock) ----

func (d *data) userByName(name string) *User {
	for _, u := range d.Users {
		if strings.EqualFold(u.Username, name) {
			return u
		}
	}
	return nil
}

func (d *data) user(id string) *User {
	for _, u := range d.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (d *data) device(id string) *Device {
	for _, dv := range d.Devices {
		if dv.ID == id {
			return dv
		}
	}
	return nil
}

func (d *data) deviceBySTID(stid string) *Device {
	for _, dv := range d.Devices {
		if dv.DeviceID == stid {
			return dv
		}
	}
	return nil
}

func (d *data) space(id string) *Space {
	for _, sp := range d.Spaces {
		if sp.ID == id || sp.FolderID == id {
			return sp
		}
	}
	return nil
}

func (d *data) tokenByHash(h string) *Token {
	for _, t := range d.Tokens {
		if t.Hash == h {
			return t
		}
	}
	return nil
}

func (d *data) removeDevice(id string) {
	if dv := d.device(id); dv != nil { // what it confirmed no longer counts
		for _, x := range d.Devices {
			x.Trust.Vouches = slices.DeleteFunc(append([]*Vouch(nil), x.Trust.Vouches...), func(v *Vouch) bool { return v.By == dv.DeviceID })
		}
	}
	out := d.Devices[:0]
	for _, dv := range d.Devices {
		if dv.ID != id {
			out = append(out, dv)
		}
	}
	d.Devices = out
	toks := d.Tokens[:0]
	for _, t := range d.Tokens {
		if t.DeviceID != id {
			toks = append(toks, t)
		}
	}
	d.Tokens = toks
	for _, sp := range d.Spaces {
		ms := sp.Members[:0]
		for _, m := range sp.Members {
			if m.DeviceID != id {
				ms = append(ms, m)
			}
		}
		sp.Members = ms
	}
}

func (sp *Space) member(deviceRowID string) *Member {
	for _, m := range sp.Members {
		if m.DeviceID == deviceRowID {
			return m
		}
	}
	return nil
}

// ---- random helpers ----

const codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O/1/I/L

// RandomCode returns a human friendly code (no ambiguous characters).
func RandomCode(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(b)
}

// RandomString returns a URL safe random string.
func RandomString(n int) string {
	const al = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = al[int(b[i])%len(al)]
	}
	return string(b)
}

func newID() string { return RandomString(12) }

func hashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// RelayToken returns the token clients must present to the relay.
func (s *Store) RelayToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.d.Settings.RelayToken
}

// NeedsSetup reports whether no admin exists yet.
func (s *Store) NeedsSetup() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.d.Users) == 0
}
