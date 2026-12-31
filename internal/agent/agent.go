// Package agent is the FerryNest client core: it supervises the Syncthing
// engine, follows the desired state published by the hub and translates it
// into engine configuration, and aggregates status for the UI.
package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/engine"
	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
	"github.com/Bizenits/FerryNest/internal/hubhost"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/netpath"
	"github.com/Bizenits/FerryNest/internal/platform"
	"github.com/Bizenits/FerryNest/internal/stclient"
	"golang.org/x/crypto/bcrypt"
)

// Shell abstracts the desktop integration (Wails window/tray) so the same
// agent also runs headless.
type Shell interface {
	Mode() string // "gui" or "headless"
	PickFolder(title string) (string, error)
	Clipboard() string
	Notify(title, body string)
	AutostartEnabled() bool
	SetAutostart(on bool) error
	StatusChanged(overall string, summary string)
	// Attention brings the window to the front (approval dialogs).
	Attention()
}

type Activity struct {
	Time     time.Time `json:"time"`
	FolderID string    `json:"folderId"`
	Space    string    `json:"space"`
	Path     string    `json:"path"`
	Action   string    `json:"action"`
	Dir      string    `json:"dir"`             // up | down | agent
	Agent    string    `json:"agent,omitempty"` // which AI agent did it (dir = agent)
	Error    string    `json:"error,omitempty"`
}

type Agent struct {
	Version string

	dir     string
	cfgPath string
	shell   Shell

	mu  sync.Mutex
	cfg *Config

	eng           *engine.Engine
	engineGen     int
	myID          string
	engineVersion string

	hubState    *hub.StateView
	peers       map[string]hub.DeviceView
	hubOnline   bool
	hubErr      string
	revoked     bool
	hubCancel   context.CancelFunc
	rootCtx     context.Context
	reconErr    string
	joining     map[string]bool
	pendingDrop []string
	pendingLink string

	folderStatus map[string]stclient.FolderStatus
	folderErrors map[string][]stclient.FolderError
	completion   map[string]map[string]float64
	conns        stclient.Connections
	upRate       int64
	downRate     int64
	lastIn       int64
	lastOut      int64
	lastRateAt   time.Time
	activity     []Activity
	lastOverall  string
	lastShellAt  time.Time // last tray/status update (throttled while syncing)
	lastState    string

	// engine status cache: FolderSummary events replace most polling of
	// the expensive /rest/db/status and /rest/db/completion endpoints
	summaryAt     map[string]time.Time // folder → last FolderSummary event
	errorsAt      map[string]time.Time // folder → last /rest/folder/errors
	engFolders    []stclient.Obj       // cached /rest/config/folders
	engFoldersAt  time.Time
	engFoldersGen int
	engFoldersCW  uint64 // stclient.ConfigWrites() when cached

	approvals []*Approval

	appliedNet     string
	appliedIgnores map[string]string

	// LAN host mode
	lan        *hub.Embedded
	lanErr     string
	lastRefind time.Time

	// standalone server run by this app (hosted.go)
	hosted    *hubhost.Host
	hostedErr string

	// network paths
	ifaces    []netpath.Interface
	ifaceFP   string
	paths     map[string][]netpath.Result // peer device ID → measured paths
	pathKick  chan struct{}
	netErrors []string

	// live statistics
	peerRate   map[string][2]int64 // device ID → up, down bytes/s
	peerBytes  map[string][2]int64
	folderRate map[string]float64 // folder → download rate (bytes/s, smoothed)
	lastNeed   map[string]needSample
	history    []RatePoint
	hubRTT     time.Duration
	disk       map[string][2]uint64 // folder → free, total
	conflicts  map[string]int
	remoteNeed map[string]map[string]int64 // folder → device → bytes the peer still needs

	mac platform.MacStatus // macOS signature / quarantine state

	// relocations in progress / failed
	moving   map[string]string // folder → "moving" | error text
	recreate map[string]bool   // re-add folder from scratch at its new path

	kick       chan struct{}
	statusKick chan struct{}

	guards *guardManager // agent guard and content digests (guard.go)
	fleet  fleetState    // holds and lease timers (fleet.go)

	// computers waiting for confirmation (trust.go)
	waiting    []NewDevice
	asked      map[string]bool // device IDs the user was notified about
	publishing bool

	latestVersion string // newest release (update.go)
}

func New(version, dir string, shell Shell) (*Agent, error) {
	if dir == "" {
		dir = platform.ConfigDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	a := &Agent{Version: version, dir: dir, cfgPath: filepath.Join(dir, "client.json"), shell: shell,
		peers: map[string]hub.DeviceView{}, joining: map[string]bool{},
		folderStatus: map[string]stclient.FolderStatus{}, folderErrors: map[string][]stclient.FolderError{},
		completion: map[string]map[string]float64{}, appliedIgnores: map[string]string{},
		paths: map[string][]netpath.Result{}, pathKick: make(chan struct{}, 1),
		peerRate: map[string][2]int64{}, peerBytes: map[string][2]int64{}, folderRate: map[string]float64{},
		lastNeed: map[string]needSample{}, disk: map[string][2]uint64{}, conflicts: map[string]int{},
		remoteNeed: map[string]map[string]int64{}, moving: map[string]string{}, recreate: map[string]bool{},
		kick: make(chan struct{}, 1), statusKick: make(chan struct{}, 1), guards: newGuardManager()}
	cfg, err := loadConfig(a.cfgPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	a.cfg = cfg
	i18n.SetApp(a.langLocked())
	changed := false
	if cfg.APIKey == "" {
		cfg.APIKey = randHex(16)
		changed = true
	}
	if cfg.GUIPassword == "" {
		cfg.GUIPassword = randHex(8)
		changed = true
	}
	if p := os.Getenv("FERRYNEST_LISTEN_PORT"); p != "" {
		cfg.ListenPort, _ = strconv.Atoi(p)
	} else if cfg.ListenPort == 0 {
		cfg.ListenPort = pickListenPort()
		changed = true
	}
	if cfg.SyncRoot == "" {
		cfg.SyncRoot = platform.DefaultSyncRoot()
		if v := os.Getenv("FERRYNEST_SYNC_ROOT"); v != "" { // e.g. a NAS app's shared folder
			cfg.SyncRoot = v
		}
		changed = true
	}
	if changed {
		if err := saveConfig(a.cfgPath, cfg); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// pickListenPort prefers Syncthing's default port but avoids clashing with
// a Syncthing the user may already run.
func pickListenPort() int {
	for p := 22000; p < 22100; p++ {
		t, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err != nil {
			continue
		}
		u, err := net.ListenPacket("udp", fmt.Sprintf(":%d", p))
		t.Close()
		if err != nil {
			continue
		}
		u.Close()
		return p
	}
	return 22000
}

func (a *Agent) save() {
	if err := saveConfig(a.cfgPath, a.cfg); err != nil {
		log.Printf("save config: %v", err)
	}
}

func (a *Agent) Kick() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

func (a *Agent) kickStatus() {
	select {
	case a.statusKick <- struct{}{}:
	default:
	}
}

// Start launches the engine and all background loops.
func (a *Agent) Start(ctx context.Context) error {
	bin, err := engine.FindBinary()
	if err != nil {
		return err
	}
	a.rootCtx = ctx
	a.eng = engine.New(bin, filepath.Join(a.dir, "engine"), a.cfg.APIKey)
	a.eng.ListenPort = a.cfg.ListenPort
	go a.eng.Run(ctx)
	go a.engineWatcher(ctx)
	go a.reconcileLoop(ctx)
	go a.statusLoop(ctx)
	go a.eventLoop(ctx)
	go a.pathLoop(ctx)
	go func() {
		st := platform.CheckMacApp()
		a.mu.Lock()
		a.mac = st
		a.mu.Unlock()
	}()
	go a.slowStatusLoop(ctx)
	go a.digestLoop(ctx)
	go a.updateLoop(ctx)
	a.mu.Lock()
	if a.cfg.LANHost {
		if err := a.startLANHostLocked(); err != nil {
			log.Printf("LAN host: %v", err)
		}
	}
	if err := a.startHostedLocked(); err != nil {
		log.Printf("server: %v", err)
	}
	if a.cfg.LoggedIn() {
		a.startHubLocked()
	}
	a.mu.Unlock()
	return nil
}

func (a *Agent) client() *stclient.Client {
	if a.eng == nil {
		return nil
	}
	if ok, _ := a.eng.Running(); !ok {
		return nil
	}
	return a.eng.Client()
}

func (a *Agent) engineWatcher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.eng.Started:
		}
		st := a.eng.Client()
		s, v, err := engineInfo(ctx, st)
		for wait := time.Second; err != nil && ctx.Err() == nil && a.client() == st; wait = min(2*wait, 30*time.Second) {
			// busy with a very large folder: nothing works without the
			// device ID, so keep asking
			log.Printf("engine status: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			s, v, err = engineInfo(ctx, st)
		}
		if err != nil {
			continue // stopped or restarted meanwhile
		}
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := setGUIPassword(c, st, a.cfg.GUIPassword); err != nil {
			log.Printf("engine password: %v", err)
		}
		cancel()
		a.mu.Lock()
		a.myID = s.MyID
		a.engineVersion = v
		a.engineGen++
		a.appliedNet = ""
		a.appliedIgnores = map[string]string{}
		a.mu.Unlock()
		log.Printf("engine ready %s, device ID %s", v, s.MyID)
		a.Kick()
		a.kickStatus()
	}
}

func engineInfo(ctx context.Context, st *stclient.Client) (stclient.SystemStatus, string, error) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s, err := st.Status(c)
	if err != nil {
		return s, "", err
	}
	v, _ := st.Version(c)
	return s, v, nil
}

const guiUser = "ferrynest"

// setGUIPassword protects the engine's own web page. The engine restarts its
// API listener after every such change, even to the same password, and
// refuses connections meanwhile: so write only when the password differs,
// and then wait until the API answers again.
func setGUIPassword(ctx context.Context, st *stclient.Client, password string) error {
	if g, err := st.GUI(ctx); err == nil && g.User == guiUser &&
		bcrypt.CompareHashAndPassword([]byte(g.Password), []byte(password)) == nil {
		return nil
	}
	if err := st.PatchGUI(ctx, stclient.Obj{"user": guiUser, "password": password}); err != nil {
		return err
	}
	// The old listener may answer a moment longer: ask for a few answers in
	// a row before trusting it.
	for good := 0; good < 5; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if st.Health(ctx) == nil {
			good++
		} else {
			good = 0
		}
	}
	return nil
}

// waitMyID blocks until the engine reported its device id.
func (a *Agent) waitMyID(ctx context.Context) (string, error) {
	for i := 0; i < 300; i++ {
		a.mu.Lock()
		id := a.myID
		a.mu.Unlock()
		if id != "" {
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_, e := a.eng.Running()
	return "", errors.New(a.Tf("同步引擎未就绪：%s", e))
}

// ---- hub loops ----

func (a *Agent) hubClient() *hubclient.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := hubclient.NewPinned(a.cfg.HubURL, a.cfg.Token, a.cfg.HubPin)
	c.Lang = a.langLocked()
	return c
}

func (a *Agent) startHubLocked() {
	if a.hubCancel != nil {
		a.hubCancel()
	}
	ctx, cancel := context.WithCancel(a.rootCtx)
	a.hubCancel = cancel
	go a.hubLoop(ctx)
	go a.heartbeatLoop(ctx)
}

func (a *Agent) stopHubLocked() {
	if a.hubCancel != nil {
		a.hubCancel()
		a.hubCancel = nil
	}
}

func (a *Agent) hubLoop(ctx context.Context) {
	var rev uint64
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		hc := a.hubClient()
		st, err := hc.State(ctx, rev, 50*time.Second)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if hubclient.IsUnauthorized(err) {
				a.handleRevoked()
				return
			}
			a.mu.Lock()
			a.hubOnline, a.hubErr = false, err.Error()
			a.mu.Unlock()
			if a.refindHub() {
				backoff = 2 * time.Second
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 2 * time.Second
		a.applyState(st)
		rev = st.Rev
	}
}

func (a *Agent) applyState(st *hub.StateView) {
	a.mu.Lock()
	a.hubOnline, a.hubErr = true, ""
	a.hubState = st
	a.cfg.HubName = st.HubName
	a.cfg.Username = st.User.Username
	a.cfg.IsAdmin = st.User.IsAdmin
	if st.Me != nil {
		a.cfg.DeviceRowID = st.Me.ID
		a.cfg.DeviceName = st.Me.Name
	}
	for _, d := range st.Devices {
		if _, ok := a.peers[d.ID]; !ok {
			a.peers[d.ID] = d
		}
	}
	a.acceptFirstLocked(st)
	if a.cfg.SetupPending && st.Me != nil {
		// nothing to choose (first computer, or every space already here)
		offered := 0
		for _, sp := range st.Spaces {
			if _, here := a.cfg.Spaces[sp.FolderID]; here {
				continue
			}
			for _, m := range sp.Members {
				if m.DeviceID == st.Me.ID {
					offered++
				}
			}
		}
		if offered == 0 {
			a.cfg.SetupPending = false
		}
	}
	a.save()
	a.mu.Unlock()
	a.Kick()
}

// refreshState fetches the hub state right away (after a user action) so
// the UI does not wait for the long poll round trip.
func (a *Agent) refreshState(ctx context.Context) {
	st, err := a.hubClient().State(ctx, 0, 0)
	if err == nil {
		a.applyState(st)
	}
}

func (a *Agent) handleRevoked() {
	a.mu.Lock()
	log.Printf("this device was removed from the account")
	a.revoked = true
	a.cfg.Token = ""
	a.dropSpacesLocked()
	a.hubState = nil
	a.waiting = nil
	a.peers = map[string]hub.DeviceView{}
	a.stopHubLocked()
	a.save()
	a.mu.Unlock()
	a.Kick()
	a.shell.Notify("FerryNest", a.T("此电脑已从账号中移除，同步已停止（本地文件保留）。"))
}

func (a *Agent) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		a.sendHeartbeat(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.guards.hbKick: // a new content digest
		}
	}
}

func (a *Agent) sendHeartbeat(ctx context.Context) {
	st := a.deviceStatus()
	start := time.Now()
	devs, err := a.hubClient().Heartbeat(ctx, st, platform.Name(), a.Version)
	if err == nil {
		a.mu.Lock()
		a.hubRTT = time.Since(start)
		a.mu.Unlock()
	}
	if err != nil {
		if hubclient.IsUnauthorized(err) && ctx.Err() == nil {
			a.handleRevoked()
		}
		return
	}
	a.mu.Lock()
	for _, d := range devs {
		a.peers[d.ID] = d
	}
	a.mu.Unlock()
}

// ---- engine status ----

func (a *Agent) statusLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	var last, lastCompletion time.Time
	completionWait := completionEvery
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.statusKick:
		}
		// While files stream in, events ask for a refresh many times a
		// second. Refresh at most once a second: the engine's status
		// queries are expensive and slow the sync itself down.
		if d := time.Since(last); d < time.Second {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second - d):
			}
			select { // the kick that came meanwhile is served now
			case <-a.statusKick:
			default:
			}
		}
		last = time.Now()
		withCompletion := time.Since(lastCompletion) >= completionWait
		a.refreshStatus(ctx, withCompletion)
		if withCompletion {
			lastCompletion = time.Now()
			completionWait = completionInterval(lastCompletion.Sub(last))
		}
	}
}

const (
	completionEvery  = 10 * time.Second // per-device completion (expensive)
	summaryFresh     = 30 * time.Second // FolderSummary events replace db/status this long
	foldersCacheTime = 30 * time.Second
)

// completionInterval: the engine goes through its whole index to answer how
// complete another computer is. In a very large space that takes long, so
// ask less often then and keep the cost at about 5% of the time.
func completionInterval(took time.Duration) time.Duration {
	return min(max(completionEvery, 20*took), 2*time.Minute)
}

// engineFolders returns the engine's folder configuration, cached.
func (a *Agent) engineFolders(ctx context.Context, st *stclient.Client) ([]stclient.Obj, error) {
	a.mu.Lock()
	if a.engFolders != nil && a.engFoldersGen == a.engineGen && a.engFoldersCW == stclient.ConfigWrites() &&
		time.Since(a.engFoldersAt) < foldersCacheTime {
		f := a.engFolders
		a.mu.Unlock()
		return f, nil
	}
	gen, cw := a.engineGen, stclient.ConfigWrites()
	a.mu.Unlock()
	f, err := st.Folders(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.engFolders, a.engFoldersAt, a.engFoldersGen, a.engFoldersCW = f, time.Now(), gen, cw
	a.mu.Unlock()
	return f, nil
}

// applyFolderSummary stores the status a FolderSummary event carries.
func (a *Agent) applyFolderSummary(data json.RawMessage) {
	var ev struct {
		Folder  string                `json:"folder"`
		Summary stclient.FolderStatus `json:"summary"`
	}
	if json.Unmarshal(data, &ev) != nil || ev.Folder == "" {
		return
	}
	a.mu.Lock()
	if a.summaryAt == nil {
		a.summaryAt = map[string]time.Time{}
	}
	a.summaryAt[ev.Folder] = time.Now()
	if a.folderStatus == nil {
		a.folderStatus = map[string]stclient.FolderStatus{}
	}
	a.folderStatus[ev.Folder] = ev.Summary
	a.mu.Unlock()
}

func (a *Agent) refreshStatus(ctx context.Context, withCompletion bool) {
	st := a.client()
	if st == nil {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conns, err := st.Connections(c)
	if err == nil {
		now := time.Now()
		a.mu.Lock()
		if !a.lastRateAt.IsZero() {
			dt := now.Sub(a.lastRateAt).Seconds()
			if dt > 0 {
				a.downRate = max(0, int64(float64(conns.Total.InBytesTotal-a.lastIn)/dt))
				a.upRate = max(0, int64(float64(conns.Total.OutBytesTotal-a.lastOut)/dt))
				rates := map[string][2]int64{}
				for id, cn := range conns.Connections {
					if prev, ok := a.peerBytes[id]; ok && cn.Connected {
						rates[id] = [2]int64{max(0, int64(float64(cn.OutBytesTotal-prev[0])/dt)), max(0, int64(float64(cn.InBytesTotal-prev[1])/dt))}
					}
				}
				a.peerRate = rates
				a.history = append(a.history, RatePoint{T: now.Unix(), Up: a.upRate, Down: a.downRate})
				if len(a.history) > historyLen {
					a.history = a.history[len(a.history)-historyLen:]
				}
			}
		}
		a.peerBytes = map[string][2]int64{}
		for id, cn := range conns.Connections {
			a.peerBytes[id] = [2]int64{cn.OutBytesTotal, cn.InBytesTotal}
		}
		a.lastIn, a.lastOut, a.lastRateAt = conns.Total.InBytesTotal, conns.Total.OutBytesTotal, now
		a.conns = conns
		a.mu.Unlock()
	}
	folders, err := a.engineFolders(c, st)
	if err != nil {
		return
	}
	statuses := map[string]stclient.FolderStatus{}
	errs := map[string][]stclient.FolderError{}
	comp := map[string]map[string]float64{}
	need := map[string]map[string]int64{}
	a.mu.Lock()
	cached := map[string]stclient.FolderStatus{}
	for id, at := range a.summaryAt {
		if time.Since(at) < summaryFresh {
			if fs, ok := a.folderStatus[id]; ok {
				cached[id] = fs
			}
		}
	}
	prevErrs := a.folderErrors
	errorsAt := map[string]time.Time{}
	for k, v := range a.errorsAt {
		errorsAt[k] = v
	}
	a.mu.Unlock()
	for _, f := range folders {
		id := fmt.Sprint(f["id"])
		fs, ok := cached[id]
		if !ok {
			if fs, err = st.FolderStatus(c, id); err != nil {
				continue
			}
		}
		statuses[id] = fs
		if fs.PullErrors > 0 || fs.Errors > 0 {
			if time.Since(errorsAt[id]) < 10*time.Second && prevErrs[id] != nil {
				errs[id] = prevErrs[id]
			} else if fe, err := st.FolderErrors(c, id); err == nil {
				errs[id] = fe
				errorsAt[id] = time.Now()
			}
		}
		if withCompletion {
			comp[id] = map[string]float64{}
			need[id] = map[string]int64{}
			devs, _ := f["devices"].([]any)
			for _, d := range devs {
				dm, _ := d.(map[string]any)
				did := fmt.Sprint(dm["deviceID"])
				if cn, ok := conns.Connections[did]; ok && cn.Connected {
					if cp, err := st.Completion(c, id, did); err == nil {
						comp[id][did] = cp.Completion
						need[id][did] = cp.NeedBytes
					}
				}
			}
		}
	}
	a.mu.Lock()
	a.folderStatus = statuses
	a.folderErrors = errs
	a.errorsAt = errorsAt
	if withCompletion {
		a.completion = comp
		a.remoteNeed = need
	}
	a.updateFolderRatesLocked(statuses)
	a.mu.Unlock()
	a.publishStatus()
}

func (a *Agent) publishStatus() {
	v := a.State()
	summary := v.Overall.Text
	a.mu.Lock()
	changed := a.lastOverall != v.Overall.State+summary
	// the tray is redrawn on the UI thread: a new state at once, a new
	// progress text at most every 3 seconds
	if changed && v.Overall.State == a.lastState && time.Since(a.lastShellAt) < 3*time.Second {
		changed = false
	}
	if changed {
		a.lastOverall, a.lastState, a.lastShellAt = v.Overall.State+summary, v.Overall.State, time.Now()
	}
	a.mu.Unlock()
	if changed {
		a.shell.StatusChanged(v.Overall.State, summary)
	}
}

func overallText(lang string, o Overall) string {
	switch o.State {
	case "synced":
		return i18n.T(lang, "已全部同步")
	case "syncing":
		if o.NeedBytes > 0 {
			return i18n.Tf(lang, "正在同步 · 剩余 %s", humanBytes(o.NeedBytes))
		}
		return i18n.T(lang, "正在同步…")
	case "paused":
		return i18n.T(lang, "已暂停")
	case "error":
		return i18n.T(lang, "同步出现问题")
	case "offline":
		return i18n.T(lang, "无法连接服务器")
	case "setup":
		return i18n.T(lang, "尚未连接")
	case "revoked":
		return i18n.T(lang, "此电脑已从账号中移除")
	case "pending":
		return i18n.T(lang, "等待管理员批准")
	case "starting":
		return i18n.T(lang, "正在启动…")
	}
	return "FerryNest"
}

func humanBytes(n int64) string {
	f := float64(n)
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

func (a *Agent) deviceStatus() hub.DeviceStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	ds := hub.DeviceStatus{Spaces: map[string]hub.SpaceStatus{}, Connections: map[string]string{}, UpRate: a.upRate, DownRate: a.downRate}
	for id, fs := range a.folderStatus {
		ls := a.cfg.Spaces[id]
		state, prog := folderState(ls, fs, true, true)
		ss := hub.SpaceStatus{State: state, Completion: prog, GlobalBytes: fs.GlobalBytes,
			NeedBytes: fs.NeedBytes, GlobalFiles: fs.GlobalFiles, Errors: fs.PullErrors + fs.Errors}
		a.digestStatusLocked(id, &ss)
		ds.Spaces[id] = ss
	}
	for id, c := range a.conns.Connections {
		if c.Connected {
			ds.Connections[id] = connKind(c)
		}
	}
	ds.Endpoints = a.endpointsLocked()
	return ds
}

func connKind(c stclient.Connection) string {
	switch {
	case strings.Contains(c.Type, "relay"):
		return "relay"
	case c.IsLocal:
		return "lan"
	default:
		return "wan"
	}
}

// ---- events ----

func (a *Agent) eventLoop(ctx context.Context) {
	since, gen := 0, -1
	for ctx.Err() == nil {
		st := a.client()
		a.mu.Lock()
		g := a.engineGen
		a.mu.Unlock()
		if st == nil {
			time.Sleep(time.Second)
			continue
		}
		if g != gen {
			since, gen = 0, g
		}
		evs, err := st.Events(ctx, since, 50*time.Second,
			"ItemFinished,LocalChangeDetected,StateChanged,FolderErrors,DeviceConnected,DeviceDisconnected,FolderSummary")
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		statusChanged := false
		for _, ev := range evs {
			if ev.ID > since {
				since = ev.ID
			}
			switch ev.Type {
			case "ItemFinished":
				var d struct {
					Item   string  `json:"item"`
					Folder string  `json:"folder"`
					Error  *string `json:"error"`
					Type   string  `json:"type"`
					Action string  `json:"action"`
				}
				if json.Unmarshal(ev.Data, &d) == nil && (d.Type == "file" || d.Action == "delete") {
					act := Activity{Time: ev.Time, FolderID: d.Folder, Path: d.Item, Action: d.Action, Dir: "down"}
					if d.Error != nil {
						act.Error = *d.Error
					}
					a.addActivity(act)
					if strings.Contains(d.Item, ".sync-conflict-") && d.Error == nil {
						a.notify(a.T("发现冲突文件"), a.Tf("「%s」在多台设备上同时被修改，已保留两个版本。", filepath.Base(d.Item)))
					}
				}
				statusChanged = true
			case "LocalChangeDetected":
				var d struct {
					Folder string `json:"folder"`
					Path   string `json:"path"`
					Action string `json:"action"`
					Type   string `json:"type"`
				}
				if json.Unmarshal(ev.Data, &d) == nil && (d.Type == "file" || d.Action == "deleted") {
					act := map[string]string{"added": "add", "deleted": "delete", "modified": "update"}[d.Action]
					if act == "" {
						act = d.Action
					}
					a.addActivity(Activity{Time: ev.Time, FolderID: d.Folder, Path: d.Path, Action: act, Dir: "up"})
				}
			case "FolderSummary":
				a.applyFolderSummary(ev.Data)
				statusChanged = true
			default:
				statusChanged = true
			}
		}
		if statusChanged {
			a.kickStatus()
		}
		// While thousands of files arrive the engine answers every poll at
		// once; wait a moment so events come in batches.
		if len(evs) > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
}

func (a *Agent) addActivity(act Activity) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hubState != nil {
		for _, sp := range a.hubState.Spaces {
			if sp.FolderID == act.FolderID {
				act.Space = sp.Name
			}
		}
	}
	a.activity = append(a.activity, act)
	if len(a.activity) > 200 {
		a.activity = a.activity[len(a.activity)-200:]
	}
}

func (a *Agent) notify(title, body string) {
	a.mu.Lock()
	on := a.cfg.NotificationsOn()
	a.mu.Unlock()
	if on {
		a.shell.Notify(title, body)
	}
}

// notifyAlways ignores the notification setting (approval requests).
func (a *Agent) notifyAlways(title, body string) { a.shell.Notify(title, body) }

// Lang is the effective UI language of this client.
func (a *Agent) Lang() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.langLocked()
}

func (a *Agent) langLocked() string {
	if l := i18n.Normalize(a.cfg.Language); l != "" {
		return l
	}
	return i18n.Detect()
}

// T translates a message into the client language.
func (a *Agent) T(s string) string { return i18n.T(a.Lang(), s) }

// Tf translates a format string into the client language.
func (a *Agent) Tf(f string, args ...any) string { return i18n.Tf(a.Lang(), f, args...) }

// SetPendingDrop is called by the shell when folders are dropped on the window.
func (a *Agent) SetPendingDrop(paths []string) {
	a.mu.Lock()
	a.pendingDrop = paths
	a.mu.Unlock()
}

// SetPendingLink is called when the app is opened via ferrynest:// link.
func (a *Agent) SetPendingLink(link string) {
	a.mu.Lock()
	a.pendingLink = link
	a.mu.Unlock()
}

// Shutdown stops hub loops (engine stops with the root context).
func (a *Agent) Shutdown() {
	a.mu.Lock()
	a.stopHubLocked()
	a.save()
	if a.lan != nil {
		a.lan.Close()
		a.lan = nil
	}
	if a.hosted != nil {
		a.hosted.Close()
		a.hosted = nil
	}
	a.mu.Unlock()
}
