package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/ignore"
	"github.com/Bizenits/FerryNest/internal/stclient"
)

type folderSpec struct {
	ID, Label, Path, Mode string
	Devices               []string // syncthing device ids incl. me
	Paused                bool
	VersioningDays        int
	Ignore                []string
	Guarded               bool // the agent guard drives scanning (guard.go)
}

// A failed reconcile is tried again after retryFirst, then less and less
// often: an engine that is busy with a very large folder answers late, and
// more requests only slow it down further.
const (
	retryFirst = 10 * time.Second
	retryMax   = 5 * time.Minute
)

func nextRetry(last time.Duration) time.Duration {
	if last <= 0 {
		return retryFirst
	}
	return min(2*last, retryMax)
}

func (a *Agent) reconcileLoop(ctx context.Context) {
	var retry time.Duration
	var timer *time.Timer
	gen := -1
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.kick:
		}
		// debounce bursts of changes
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
		if timer != nil { // at most one retry is waiting
			timer.Stop()
		}
		a.mu.Lock()
		if a.engineGen != gen { // a restarted engine starts afresh
			gen, retry = a.engineGen, 0
		}
		a.mu.Unlock()
		c, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := a.reconcile(c)
		cancel()
		a.mu.Lock()
		if err != nil {
			a.reconErr = err.Error()
			log.Printf("apply engine config: %v", err)
		} else {
			a.reconErr = ""
		}
		a.mu.Unlock()
		if err != nil {
			retry = nextRetry(retry)
			timer = time.AfterFunc(retry, a.Kick)
		} else {
			retry = 0
		}
		a.kickStatus()
	}
}

func devFlag(name string) bool { return os.Getenv(name) != "" }

// stunStart keeps STUN off unless the server provides STUN servers.
func stunStart(stun []string) int {
	if len(stun) == 0 {
		return 0
	}
	return 180 // Syncthing's default
}

func (a *Agent) networkOptions(n *hub.NetworkView, localNets []string) stclient.Obj {
	a.mu.Lock()
	port, send, recv := a.cfg.ListenPort, a.cfg.MaxSendKbps, a.cfg.MaxRecvKbps
	a.mu.Unlock()
	listen := []string{fmt.Sprintf("tcp://0.0.0.0:%d", port), fmt.Sprintf("quic://0.0.0.0:%d", port)}
	disco, stun := []string{}, []string{}
	relays := false
	if n != nil {
		listen = append(listen, n.Relays...)
		disco = append(disco, n.Discovery...)
		stun = append(stun, n.Stun...)
		relays = len(n.Relays) > 0
		if n.AllowPublic {
			listen = append(listen, "dynamic+https://relays.syncthing.net/endpoint")
			disco = append(disco, "default")
			stun = append(stun, "default")
		}
		if devFlag("FERRYNEST_DEV_RELAY_ONLY") { // testing: force traffic through the hub relay
			listen = append([]string{}, n.Relays...)
		}
	}
	o := stclient.Obj{
		"listenAddresses":       listen,
		"globalAnnounceServers": disco,
		"globalAnnounceEnabled": len(disco) > 0,
		"localAnnounceEnabled":  !devFlag("FERRYNEST_DEV_NO_LOCAL") && !devFlag("FERRYNEST_DEV_RELAY_ONLY"),
		"relaysEnabled":         relays,
		"natEnabled":            !devFlag("FERRYNEST_DEV_RELAY_ONLY"),
		"stunServers":           stun,
		"stunKeepaliveStartS":   stunStart(stun), // 0 = STUN off (an empty list reads back as "default")
		"maxSendKbps":           send,
		"maxRecvKbps":           recv,
		"urAccepted":            -1,
		"crashReportingEnabled": false,
		"autoUpgradeIntervalH":  0,
		"startBrowser":          false,
		"announceLANAddresses":  true,
		"alwaysLocalNets":       localNets,
	}
	return o
}

func (a *Agent) reconcile(ctx context.Context) error {
	st := a.client()
	if st == nil {
		return nil
	}
	a.mu.Lock()
	myID := a.myID
	state := a.hubState
	setupPending := a.cfg.SetupPending
	loggedIn := a.cfg.LoggedIn() && !a.revoked
	spaces := map[string]LocalSpace{}
	for k, v := range a.cfg.Spaces {
		spaces[k] = *v
	}
	a.mu.Unlock()
	if myID == "" {
		return nil
	}

	// Logged in but the hub state has not arrived yet (startup, hub
	// offline): keep the engine exactly as configured last time so already
	// paired devices continue to sync.
	if loggedIn && (state == nil || state.Me == nil) {
		return nil
	}

	// 1. network options
	var net *hub.NetworkView
	if loggedIn && state != nil {
		net = &state.Network
	}
	// best path per peer (see paths.go)
	peerAddrs := map[string][]string{}
	localNets := []string{}
	if loggedIn && state != nil {
		a.mu.Lock()
		for _, d := range state.Devices {
			if d.DeviceID == myID {
				continue
			}
			addrs, local := a.peerAddressesLocked(d.DeviceID, d.ID)
			peerAddrs[d.DeviceID] = addrs
			if local != "" {
				localNets = append(localNets, local)
			}
		}
		a.mu.Unlock()
		sort.Strings(localNets)
	}
	opts := a.networkOptions(net, localNets)
	key, _ := json.Marshal(opts)
	a.mu.Lock()
	applied := a.appliedNet
	a.mu.Unlock()
	if string(key) != applied {
		if err := st.PatchOptions(ctx, opts); err != nil {
			return errors.New(a.Tf("设置网络参数：%v", err))
		}
		a.mu.Lock()
		a.appliedNet = string(key)
		a.mu.Unlock()
	}

	// 2. desired state
	devs, err := st.Devices(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, d := range devs {
		known[fmt.Sprint(d["deviceID"])] = true
	}
	desiredDevices := map[string]string{}
	desiredFolders := map[string]folderSpec{}
	if loggedIn && state != nil && state.Me != nil {
		// only computers the user confirmed (trust.go)
		trusted := a.updateTrust(state, myID, known)
		rowToST := map[string]string{}
		for _, d := range state.Devices {
			if trusted[d.DeviceID] != nil {
				rowToST[d.ID] = d.DeviceID
				desiredDevices[d.DeviceID] = d.Name
			}
		}
		for _, sp := range state.Spaces {
			var me *hub.Member
			for _, m := range sp.Members {
				if m.DeviceID == state.Me.ID {
					me = m
				}
			}
			ls, mapped := spaces[sp.FolderID]
			if me == nil {
				if mapped { // left on another device or uninvited
					a.mu.Lock()
					a.rememberPathLocked(sp.FolderID)
					delete(a.cfg.Spaces, sp.FolderID)
					a.save()
					a.mu.Unlock()
				}
				continue
			}
			if !mapped {
				// Same folder still in the old Syncthing here: take it over in
				// place via the migration dialog instead of a second copy.
				if a.hasLegacyFolder(sp.SourceID) {
					continue
				}
				if me.Status == hub.MemberJoined || (state.Me.AutoJoin && !setupPending) {
					a.startAutoJoin(sp, me.Mode)
				}
				continue
			}
			if me.Status != hub.MemberJoined {
				a.startMarkJoined(sp.ID, me.Mode)
			}
			devs := []string{myID}
			for _, m := range sp.Members {
				if m.DeviceID != state.Me.ID && m.Status == hub.MemberJoined && rowToST[m.DeviceID] != "" &&
					trusted[rowToST[m.DeviceID]].allows(sp.FolderID) {
					devs = append(devs, rowToST[m.DeviceID])
				}
			}
			mode, held := a.effectiveMode(sp, me.Mode, state.Me.ID) // membership mode + lease + hold (fleet.go)
			desiredFolders[sp.FolderID] = folderSpec{ID: sp.FolderID, Label: sp.Name, Path: ls.Path, Mode: mode,
				Devices: devs, Paused: ls.Paused || held, VersioningDays: sp.VersioningDays,
				Ignore: ignore.Render(sp.Ignore.Templates, sp.Ignore.Custom)}
		}
		// spaces deleted on the hub
		a.mu.Lock()
		for id := range a.cfg.Spaces {
			found := false
			for _, sp := range state.Spaces {
				if sp.FolderID == id {
					found = true
				}
			}
			if !found {
				delete(a.cfg.Spaces, id)
				a.save()
			}
		}
		a.mu.Unlock()
	}

	a.applyGuards(desiredFolders)

	// 3. devices
	have := map[string]stclient.Obj{}
	for _, d := range devs {
		id := fmt.Sprint(d["deviceID"])
		if id == myID {
			continue
		}
		have[id] = d
		if _, ok := desiredDevices[id]; !ok {
			if err := st.DeleteDevice(ctx, id); err != nil {
				return errors.New(a.Tf("移除设备：%v", err))
			}
		}
	}
	for id, name := range desiredDevices {
		want := peerAddrs[id]
		if len(want) == 0 {
			want = []string{"dynamic"}
		}
		d, ok := have[id]
		if !ok {
			def, err := st.DefaultDevice(ctx)
			if err != nil {
				return err
			}
			d = def
			d["deviceID"] = id
			d["autoAcceptFolders"] = false
			d["introducer"] = false
			d["paused"] = false
		} else if fmt.Sprint(d["name"]) == name && sameStrings(d["addresses"], want) {
			continue
		}
		d["name"] = name
		d["addresses"] = want
		if err := st.PutDevice(ctx, d); err != nil {
			return errors.New(a.Tf("添加设备：%v", err))
		}
	}

	// 4. folders
	folders, err := st.Folders(ctx)
	if err != nil {
		return err
	}
	haveF := map[string]stclient.Obj{}
	for _, f := range folders {
		id := fmt.Sprint(f["id"])
		haveF[id] = f
		if _, ok := desiredFolders[id]; !ok {
			if err := st.DeleteFolder(ctx, id); err != nil {
				return errors.New(a.Tf("移除文件夹：%v", err))
			}
			a.mu.Lock()
			delete(a.appliedIgnores, id)
			a.mu.Unlock()
		}
	}
	for id, spec := range desiredFolders {
		a.mu.Lock()
		fresh := a.recreate[id]
		a.mu.Unlock()
		if _, exists := haveF[id]; exists && fresh {
			// Switched to another existing folder: start a new index so
			// files missing there are downloaded, never deleted elsewhere.
			if err := st.DeleteFolder(ctx, id); err != nil {
				return errors.New(a.Tf("移除文件夹：%v", err))
			}
			delete(haveF, id)
			a.mu.Lock()
			delete(a.appliedIgnores, id)
			a.mu.Unlock()
		}
		if fresh {
			a.mu.Lock()
			delete(a.recreate, id)
			a.mu.Unlock()
		}
		if err := os.MkdirAll(spec.Path, 0o755); err != nil {
			return errors.New(a.Tf("无法创建文件夹 %s：%v", spec.Path, err))
		}
		ignKey := strings.Join(spec.Ignore, "\n")
		a.mu.Lock()
		ignApplied := a.appliedIgnores[id] == ignKey
		a.mu.Unlock()
		f, exists := haveF[id]
		if !ignApplied {
			// Write .stignore before the folder is (re)scanned so ignored
			// content (node_modules…) is never indexed.
			if err := writeIgnoreFile(spec.Path, spec.Ignore); err != nil {
				return err
			}
			if exists {
				if err := st.SetIgnores(ctx, id, spec.Ignore); err != nil {
					return errors.New(a.Tf("设置忽略规则：%v", err))
				}
			}
		}
		if !exists {
			def, err := st.DefaultFolder(ctx)
			if err != nil {
				return err
			}
			f = def
		}
		if exists && !folderDiffers(f, spec) {
			if !ignApplied {
				a.mu.Lock()
				a.appliedIgnores[id] = ignKey
				a.mu.Unlock()
			}
			continue
		}
		applyFolderSpec(f, spec)
		if err := st.PutFolder(ctx, f); err != nil {
			return errors.New(a.Tf("配置空间「%s」：%v", spec.Label, err))
		}
		a.mu.Lock()
		a.appliedIgnores[id] = ignKey
		a.mu.Unlock()
	}
	return nil
}

func sameStrings(v any, want []string) bool {
	have, _ := v.([]any)
	if len(have) != len(want) {
		return false
	}
	for i := range have {
		if fmt.Sprint(have[i]) != want[i] {
			return false
		}
	}
	return true
}

func writeIgnoreFile(dir string, lines []string) error {
	p := filepath.Join(dir, ".stignore")
	content := "// Managed by FerryNest (由 FerryNest 管理): edit ignore rules in the FerryNest app.\n" + strings.Join(lines, "\n") + "\n"
	if b, err := os.ReadFile(p); err == nil && string(b) == content {
		return nil
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func versioningObj(days int) stclient.Obj {
	if days <= 0 {
		return stclient.Obj{"type": "", "params": stclient.Obj{}, "cleanupIntervalS": 3600, "fsPath": "", "fsType": "basic"}
	}
	return stclient.Obj{"type": "staggered",
		"params":           stclient.Obj{"maxAge": strconv.Itoa(days * 86400)},
		"cleanupIntervalS": 3600, "fsPath": "", "fsType": "basic"}
}

func applyFolderSpec(f stclient.Obj, s folderSpec) {
	f["id"] = s.ID
	f["label"] = s.Label
	f["path"] = s.Path
	f["type"] = s.Mode
	f["paused"] = s.Paused
	f["fsWatcherEnabled"] = !s.Guarded
	f["fsWatcherDelayS"] = 10
	f["rescanIntervalS"] = 3600
	if s.Guarded { // FerryNest scans after keeping a copy (guard.go)
		f["rescanIntervalS"] = 0
	}
	devs := make([]stclient.Obj, 0, len(s.Devices))
	for _, d := range s.Devices {
		devs = append(devs, stclient.Obj{"deviceID": d, "introducedBy": "", "encryptionPassword": ""})
	}
	f["devices"] = devs
	f["versioning"] = versioningObj(s.VersioningDays)
}

func folderDiffers(f stclient.Obj, s folderSpec) bool {
	if fmt.Sprint(f["label"]) != s.Label || filepath.Clean(fmt.Sprint(f["path"])) != filepath.Clean(s.Path) ||
		fmt.Sprint(f["type"]) != s.Mode || f["paused"] != s.Paused || f["fsWatcherEnabled"] != !s.Guarded {
		return true
	}
	var have []string
	if devs, ok := f["devices"].([]any); ok {
		for _, d := range devs {
			if m, ok := d.(map[string]any); ok {
				have = append(have, fmt.Sprint(m["deviceID"]))
			}
		}
	}
	want := append([]string(nil), s.Devices...)
	sort.Strings(have)
	sort.Strings(want)
	if strings.Join(have, ",") != strings.Join(want, ",") {
		return true
	}
	v, _ := f["versioning"].(map[string]any)
	wantV := versioningObj(s.VersioningDays)
	if fmt.Sprint(v["type"]) != fmt.Sprint(wantV["type"]) {
		return true
	}
	if s.VersioningDays > 0 {
		p, _ := v["params"].(map[string]any)
		if fmt.Sprint(p["maxAge"]) != strconv.Itoa(s.VersioningDays*86400) {
			return true
		}
	}
	return false
}

// ---- auto join ----

func (a *Agent) startAutoJoin(sp *hub.Space, mode string) {
	a.mu.Lock()
	if a.joining[sp.FolderID] {
		a.mu.Unlock()
		return
	}
	a.joining[sp.FolderID] = true
	a.mu.Unlock()
	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.joining, sp.FolderID)
			a.mu.Unlock()
		}()
		path := a.defaultPath(sp.FolderID, sp.Name)
		if err := a.joinWithPath(a.rootCtx, sp.ID, sp.FolderID, path, mode); err != nil {
			log.Printf("auto-join space %q: %v", sp.Name, err)
			return
		}
		a.notify(a.T("新的同步空间"), a.Tf("「%s」已开始同步到 %s", sp.Name, path))
	}()
}

func (a *Agent) startMarkJoined(spaceID, mode string) {
	key := "mark:" + spaceID
	a.mu.Lock()
	if a.joining[key] {
		a.mu.Unlock()
		return
	}
	a.joining[key] = true
	a.mu.Unlock()
	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.joining, key)
			a.mu.Unlock()
		}()
		_ = a.hubClient().Do(a.rootCtx, "PUT", "/spaces/"+spaceID+"/members/me", map[string]string{"status": hub.MemberJoined, "mode": mode}, nil)
	}()
}

// chooseDefaultPath returns <root>/<name>, avoiding non-empty folders that
// are not already FerryNest/Syncthing folders.
func chooseDefaultPath(root, name string) string {
	safe := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	for i := 1; ; i++ {
		n := safe
		if i > 1 {
			n = fmt.Sprintf("%s (%d)", safe, i)
		}
		p := filepath.Join(root, n)
		entries, err := os.ReadDir(p)
		if err != nil || len(entries) == 0 {
			return p
		}
		if _, err := os.Stat(filepath.Join(p, ".stfolder")); err == nil {
			return p
		}
	}
}
