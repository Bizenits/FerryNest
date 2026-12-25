package agent

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/devkey"
	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
)

// Whom this computer syncs with. The hub says which computers belong to the
// account; this file decides which of them are let in:
//
//   - A computer that joins an account accepts the computers it finds there
//     (the user just chose this server and account).
//   - Every computer that appears later must be confirmed by the user on
//     one computer that is already trusted. That computer signs the
//     confirmation with its device key, and the others accept the signature
//     (hub/trust.go). A hub that is broken into cannot add a computer.
//   - Agent devices joining with a link made on a trusted computer are
//     confirmed in advance, for the folders and the time of that link.
//   - When updating from a version without this, the computers the sync
//     engine already works with stay trusted.
//
// Trust ends when the computer is removed from the account. If it comes
// back, it needs a new confirmation.

// How a computer came to be trusted.
const (
	trustFirst = "first" // was there when this computer joined
	trustKept  = "kept"  // already synced before this feature existed
	trustMe    = "me"    // confirmed on this computer
	trustVouch = "vouch" // confirmed on another trusted computer
	trustLink  = "link"  // joined with an agent link of a trusted computer
	trustAuto  = "auto"  // confirmation is switched off here
)

// TrustEntry is this computer's own record about another computer.
type TrustEntry struct {
	How     string   `json:"how"`
	At      int64    `json:"at"`
	By      string   `json:"by,omitempty"`
	Folders []string `json:"folders,omitempty"` // agent devices: only these
	Until   int64    `json:"until,omitempty"`
	Removed int64    `json:"removed,omitempty"` // left the account at this time
}

func (e *TrustEntry) active(now int64) bool {
	return e != nil && e.Removed == 0 && (e.Until == 0 || now < e.Until)
}

// full reports whether the entry is for a whole computer of the account,
// not an agent device: only those may confirm others.
func (e *TrustEntry) full(now int64) bool {
	return e.active(now) && len(e.Folders) == 0 && e.Until == 0
}

func (e *TrustEntry) allows(folder string) bool {
	return len(e.Folders) == 0 || slices.Contains(e.Folders, folder)
}

// NewDevice is a computer waiting for the user's confirmation.
type NewDevice struct {
	ID          string    `json:"id"` // confirms exactly what is shown here
	RowID       string    `json:"rowId"`
	Name        string    `json:"name"`
	Platform    string    `json:"platform"`
	Fingerprint string    `json:"fingerprint"`
	Agent       bool      `json:"agent"`
	Spaces      []string  `json:"spaces,omitempty"` // names, agent devices
	Until       time.Time `json:"until,omitzero"`
	// Unknown: computers the new one accepted that this computer does not
	// know. That happens when a server hands out computers of its own.
	Unknown int `json:"unknown,omitempty"`
	// Old: its client is too old to say which computers it accepted.
	Old bool `json:"old,omitempty"`

	deviceID string
	folders  []string
}

// Fingerprint is the short form of a device ID people compare.
func Fingerprint(deviceID string) string {
	if p := strings.SplitN(deviceID, "-", 3); len(p) == 3 {
		return p[0] + "-" + p[1]
	}
	return deviceID
}

func (a *Agent) deviceKey() (*devkey.Key, error) {
	return devkey.Load(filepath.Join(a.dir, "engine"))
}

// signedDevice is deviceInfo with the proof that this computer owns its
// device ID. Hubs before 1.4 hand out no challenge; they get no proof.
func (a *Agent) signedDevice(ctx context.Context, hc *hubclient.Client, hubID, linkKey string) (hub.DeviceInfo, error) {
	dev, err := a.deviceInfo(ctx)
	if err != nil {
		return dev, err
	}
	if hc.Pin != "" {
		hubID = hc.Pin
	}
	if linkKey != "" {
		seed, err := base64.RawURLEncoding.DecodeString(linkKey)
		if err != nil || len(seed) != ed25519.SeedSize {
			return dev, uerr("连接链接不完整，请重新复制整个链接")
		}
		sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), hub.LinkJoinMessage(hubID, dev.DeviceID))
		dev.LinkSig = base64.StdEncoding.EncodeToString(sig)
	}
	challenge := hc.Challenge(ctx)
	if challenge == "" {
		return dev, nil
	}
	key, err := a.deviceKey()
	if err != nil || key.ID != dev.DeviceID {
		log.Printf("device key: %v", err)
		return dev, nil
	}
	sig, err := key.Sign(hub.ProofMessage(hubID, challenge, dev.DeviceID))
	if err != nil {
		return dev, err
	}
	dev.Proof = &hub.DeviceProof{Challenge: challenge, Cert: key.Cert, Sig: sig}
	return dev, nil
}

func (a *Agent) trustNewLocked() bool {
	return a.cfg.TrustNew || os.Getenv("FERRYNEST_TRUST_NEW_COMPUTERS") == "1"
}

// acceptFirstLocked takes over the computers this one finds when it joins an
// account. It runs on the very first state from the hub: whoever comes
// later has to be confirmed.
func (a *Agent) acceptFirstLocked(st *hub.StateView) {
	if !a.cfg.TrustJoining || st.Me == nil || st.Pending {
		return
	}
	if a.cfg.Trust == nil {
		a.cfg.Trust = map[string]*TrustEntry{}
	}
	for i := range st.Devices {
		if d := &st.Devices[i]; d.ID != st.Me.ID && !d.Unconfirmed {
			a.cfg.Trust[d.DeviceID] = &TrustEntry{How: trustFirst, At: time.Now().UnixMilli()}
		}
	}
	a.cfg.TrustJoining = false
	a.save()
}

// updateTrust brings the trust records in line with the hub's state and
// returns the computers to sync with. known are the devices the engine
// works with now (used once, when updating from an older version).
func (a *Agent) updateTrust(st *hub.StateView, myID string, known map[string]bool) map[string]*TrustEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UnixMilli()
	hubID := a.cfg.HubID
	changed := false
	if a.cfg.Trust == nil {
		a.cfg.Trust = map[string]*TrustEntry{}
	}
	devs := map[string]*hub.DeviceView{}
	for i := range st.Devices {
		if d := &st.Devices[i]; d.DeviceID != myID {
			devs[d.DeviceID] = d
		}
	}
	add := func(id string, e *TrustEntry) {
		a.cfg.Trust[id] = e
		changed = true
	}
	if a.cfg.TrustHub == "" { // updated from a version without this file
		for id := range devs {
			if known[id] {
				add(id, &TrustEntry{How: trustKept, At: now})
			}
		}
		a.cfg.TrustHub, changed = hubID, true
	}
	a.acceptFirstLocked(st)
	if st.Me != nil && st.Me.Agent == nil && !st.Pending {
		// An agent device only sees the computers of its own spaces, so for
		// it a missing computer does not mean that it was removed.
		for id, e := range a.cfg.Trust {
			if devs[id] == nil && e.Removed == 0 {
				e.Removed, changed = now, true
			} else if e.Removed != 0 && now-e.Removed > 400*24*3600*1000 {
				delete(a.cfg.Trust, id)
				changed = true
			}
		}
	}
	// Confirmations can depend on each other: repeat until nothing changes.
	for again := true; again; {
		again = false
		for id, d := range devs {
			old := a.cfg.Trust[id]
			if old.active(now) && old.How != trustFirst {
				continue
			}
			if e := a.confirmedLocked(d, old, devs, hubID, now); e != nil {
				add(id, e)
				again = true
			}
		}
	}
	allowed := map[string]*TrustEntry{}
	var waiting []*hub.DeviceView
	for id, d := range devs {
		e := a.cfg.Trust[id]
		if !e.active(now) && a.trustNewLocked() {
			folders, until := agentScope(d, st)
			e = &TrustEntry{How: trustAuto, At: now, Folders: folders, Until: until}
			if e.active(now) {
				add(id, e)
			}
		}
		if !e.active(now) {
			waiting = append(waiting, d)
			continue
		}
		cp := *e
		allowed[id] = &cp
		if e.Until > 0 {
			a.kickAtLocked(time.UnixMilli(e.Until))
		}
	}
	a.setWaitingLocked(waiting, st)
	if changed {
		a.save()
	}
	if st.Trust && !st.Pending && st.Me != nil {
		a.publishTrustLocked(st, devs, myID, hubID, now)
	}
	return allowed
}

// confirmedLocked looks for a valid confirmation of d signed by a computer
// this one trusts. old is the earlier record, if there is one.
func (a *Agent) confirmedLocked(d *hub.DeviceView, old *TrustEntry, devs map[string]*hub.DeviceView, hubID string, now int64) *TrustEntry {
	if d.Trust == nil {
		return nil
	}
	after := int64(0) // a confirmation from before the removal is void
	if old != nil {
		after = old.Removed
	}
	signer := func(id string) string { // certificate of a trusted signer
		if id == a.myID { // a link made here
			if key, err := a.deviceKey(); err == nil {
				return key.Cert
			}
			return ""
		}
		s := devs[id]
		if id == d.DeviceID || s == nil || s.Trust == nil || !a.cfg.Trust[id].full(now) {
			return ""
		}
		return s.Trust.Cert
	}
	for _, v := range d.Trust.Vouches {
		if v == nil || v.At <= after || v.Until != 0 && v.Until <= now {
			continue
		}
		if c := signer(v.By); c != "" && devkey.Verify(v.By, c, hub.VouchMessage(hubID, d.DeviceID, v), v.Sig) == nil {
			// At stays the time of the original confirmation, however many
			// computers pass it on: one from before a removal never counts.
			return &TrustEntry{How: trustVouch, At: v.At, By: v.By, Folders: v.Folders, Until: v.Until}
		}
	}
	if g := d.Trust.Grant; g != nil && g.At > after && g.Until > now && len(g.Folders) > 0 {
		if c := signer(g.By); c != "" && devkey.Verify(g.By, c, hub.GrantMessage(hubID, g), g.Sig) == nil &&
			hub.VerifyLinkSig(hubID, d.DeviceID, g.Key, d.Trust.LinkSig) {
			return &TrustEntry{How: trustLink, At: g.At, By: g.By, Folders: g.Folders, Until: g.Until}
		}
	}
	return nil
}

// agentScope returns the folders and the end of an agent device's access.
func agentScope(d *hub.DeviceView, st *hub.StateView) (folders []string, until int64) {
	if d.Agent == nil {
		return nil, 0
	}
	folders = []string{}
	for _, sp := range st.Spaces {
		if slices.Contains(d.Agent.Spaces, sp.ID) {
			folders = append(folders, sp.FolderID)
		}
	}
	slices.Sort(folders)
	if len(folders) == 0 {
		folders = []string{"-"} // never "all folders"
	}
	return folders, d.Agent.ExpiresAt.UnixMilli()
}

func (a *Agent) setWaitingLocked(waiting []*hub.DeviceView, st *hub.StateView) {
	names := map[string]string{}
	for _, sp := range st.Spaces {
		names[sp.FolderID] = sp.Name
	}
	out := []NewDevice{}
	for _, d := range waiting {
		n := NewDevice{RowID: d.ID, Name: d.Name, Platform: d.Platform, Fingerprint: Fingerprint(d.DeviceID), Agent: d.Agent != nil, deviceID: d.DeviceID}
		var until int64
		n.folders, until = agentScope(d, st)
		if n.Agent {
			n.Until = time.UnixMilli(until)
			for _, f := range n.folders {
				if names[f] != "" {
					n.Spaces = append(n.Spaces, names[f])
				}
			}
		}
		if t := d.Trust; t != nil && t.Peers != nil && devkey.Verify(d.DeviceID, t.Cert, hub.PeersMessage(a.cfg.HubID, d.DeviceID, t.Peers), t.Peers.Sig) == nil {
			for _, p := range t.Peers.Peers {
				e := a.cfg.Trust[p]
				switch {
				case p == a.myID, e.active(time.Now().UnixMilli()):
				case e != nil && e.Removed > t.Peers.At: // removed since then
				default:
					n.Unknown++
				}
			}
		} else if st.Trust { // an older hub does not pass the list on at all
			n.Old = true
		}
		h := sha256.Sum256([]byte(fmt.Sprint(d.ID, "|", d.DeviceID, "|", strings.Join(n.folders, ","), "|", until, "|", n.Unknown, "|", n.Old)))
		n.ID = hex.EncodeToString(h[:12])
		out = append(out, n)
	}
	slices.SortFunc(out, func(x, y NewDevice) int { return cmp.Compare(x.Name, y.Name) })
	if a.asked == nil {
		a.asked = map[string]bool{}
	}
	var fresh string
	asked := map[string]bool{}
	for _, n := range out {
		asked[n.deviceID] = true
		if !a.asked[n.deviceID] {
			fresh = n.Name
		}
	}
	a.asked, a.waiting = asked, out
	if fresh != "" {
		go func() {
			a.shell.Attention()
			a.notifyAlways(a.T("有新电脑请求加入"), a.Tf("「%s」要加入你的账号。请在 FerryNest 中确认是不是你的电脑。", fresh))
		}()
	}
}

// ConfirmDevice lets a waiting computer in. id is NewDevice.ID, so what is
// confirmed is what the user saw, even if the hub changed it meanwhile.
func (a *Agent) ConfirmDevice(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, n := range a.waiting {
		if n.ID != id {
			continue
		}
		e := &TrustEntry{How: trustMe, At: time.Now().UnixMilli(), Folders: n.folders}
		if n.Agent {
			e.Until = n.Until.UnixMilli()
		}
		a.cfg.Trust[n.deviceID] = e
		a.waiting = slices.DeleteFunc(append([]NewDevice(nil), a.waiting...), func(x NewDevice) bool { return x.ID == id })
		a.save()
		a.Kick()
		return nil
	}
	return uerr("这台电脑的信息刚刚有变化，请重新查看后再确认")
}

// publishTrustLocked sends what the other computers need: this computer's
// certificate, the computers it accepted when it joined, and signed
// confirmations for every computer it trusts for a reason of its own.
func (a *Agent) publishTrustLocked(st *hub.StateView, devs map[string]*hub.DeviceView, myID, hubID string, now int64) {
	if a.publishing {
		return
	}
	type vouch struct {
		Device string `json:"device"`
		*hub.Vouch
	}
	var req struct {
		Cert    string        `json:"cert"`
		Peers   *hub.PeerList `json:"peers,omitempty"`
		Vouches []vouch       `json:"vouches,omitempty"`
	}
	mine := st.Me.Trust
	if mine == nil {
		return
	}
	need := mine.Cert == ""
	if mine.Peers == nil {
		p := &hub.PeerList{Peers: []string{}, At: now}
		for id, e := range a.cfg.Trust {
			if e.active(now) && devs[id] != nil {
				p.Peers = append(p.Peers, id)
			}
		}
		slices.Sort(p.Peers)
		req.Peers, need = p, true
	}
	if st.Me.Agent == nil {
		for id, e := range a.cfg.Trust {
			d := devs[id]
			// never pass on what was only taken over from the hub
			if d == nil || d.Trust == nil || !e.active(now) || e.How == trustFirst ||
				slices.ContainsFunc(d.Trust.Vouches, func(v *hub.Vouch) bool { return v.By == myID }) {
				continue
			}
			req.Vouches = append(req.Vouches, vouch{id, &hub.Vouch{By: myID, At: e.At, Folders: e.Folders, Until: e.Until}})
			need = true
		}
	}
	if !need {
		return
	}
	key, err := a.deviceKey()
	if err != nil || key.ID != myID {
		log.Printf("device key: %v", err)
		return
	}
	req.Cert = key.Cert
	if req.Peers != nil {
		if req.Peers.Sig, err = key.Sign(hub.PeersMessage(hubID, myID, req.Peers)); err != nil {
			return
		}
	}
	for _, v := range req.Vouches {
		if v.Sig, err = key.Sign(hub.VouchMessage(hubID, v.Device, v.Vouch)); err != nil {
			return
		}
	}
	a.publishing = true
	go func() {
		ctx, cancel := context.WithTimeout(a.rootCtx, 30*time.Second)
		defer cancel()
		err := a.hubClient().Do(ctx, "POST", "/trust", req, nil)
		a.mu.Lock()
		a.publishing = false
		a.mu.Unlock()
		if err != nil {
			log.Printf("send confirmations: %v", err)
			return
		}
		a.refreshState(ctx)
	}()
}

// newAgentGrant makes the key of an agent link and the signed grant for it.
func (a *Agent) newAgentGrant(folders []string, until time.Time) (g *hub.AgentGrant, cert, linkKey string, err error) {
	key, err := a.deviceKey()
	if err != nil {
		return nil, "", "", err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", "", err
	}
	folders = slices.Clone(folders)
	slices.Sort(folders)
	g = &hub.AgentGrant{Key: base64.StdEncoding.EncodeToString(pub),
		Vouch: hub.Vouch{By: key.ID, At: time.Now().UnixMilli(), Folders: folders, Until: until.UnixMilli()}}
	a.mu.Lock()
	hubID := a.cfg.HubID
	a.mu.Unlock()
	if g.Sig, err = key.Sign(hub.GrantMessage(hubID, g)); err != nil {
		return nil, "", "", err
	}
	return g, key.Cert, base64.RawURLEncoding.EncodeToString(priv.Seed()), nil
}
