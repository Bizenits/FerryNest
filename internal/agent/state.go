package agent

import (
	"runtime"
	"sort"
	"time"

	"github.com/opensync/opensync/internal/hub"
	"github.com/opensync/opensync/internal/i18n"
	"github.com/opensync/opensync/internal/platform"
	"github.com/opensync/opensync/internal/stclient"
)

type Overall struct {
	State     string `json:"state"` // setup | synced | syncing | paused | error | offline | revoked | starting
	Text      string `json:"text"`
	UpRate    int64  `json:"upRate"`
	DownRate  int64  `json:"downRate"`
	NeedBytes int64  `json:"needBytes"`
}

type MemberView struct {
	DeviceRowID string  `json:"deviceRowId"`
	Name        string  `json:"name"`
	IsMe        bool    `json:"isMe"`
	Online      bool    `json:"online"`
	Connected   bool    `json:"connected"`
	Status      string  `json:"status"` // joined | invited
	Mode        string  `json:"mode"`
	Completion  float64 `json:"completion"` // -1 unknown
	State       string  `json:"state"`
}

type SpaceView struct {
	ID             string                 `json:"id"`
	FolderID       string                 `json:"folderId"`
	Name           string                 `json:"name"`
	Membership     string                 `json:"membership"` // joined | invited | none
	Mode           string                 `json:"mode"`
	LocalPath      string                 `json:"localPath"`
	Paused         bool                   `json:"paused"`
	State          string                 `json:"state"`
	Progress       float64                `json:"progress"`
	GlobalBytes    int64                  `json:"globalBytes"`
	GlobalFiles    int64                  `json:"globalFiles"`
	NeedBytes      int64                  `json:"needBytes"`
	NeedFiles      int64                  `json:"needFiles"`
	LocalChanged   int64                  `json:"localChanged"`
	Errors         []stclient.FolderError `json:"errors"`
	EngineError    string                 `json:"engineError,omitempty"`
	Ignore         hub.IgnoreSpec         `json:"ignore"`
	VersioningDays int                    `json:"versioningDays"`
	Members        []MemberView           `json:"members"`
	CreatedAt      time.Time              `json:"createdAt"`
	Joining        bool                   `json:"joining"`
	LegacyPath     string                 `json:"legacyPath,omitempty"` // same folder in the old Syncthing here
}

type DeviceItem struct {
	ID         string    `json:"id"`
	DeviceID   string    `json:"deviceId"`
	Name       string    `json:"name"`
	Platform   string    `json:"platform"`
	IsMe       bool      `json:"isMe"`
	Online     bool      `json:"online"`
	LastSeen   time.Time `json:"lastSeen"`
	Connected  bool      `json:"connected"`
	Connection string    `json:"connection"` // lan | wan | relay
	Address    string    `json:"address"`
	Version    string    `json:"version"`
	AutoJoin   bool      `json:"autoJoin"`
	Spaces     int       `json:"spaces"`
}

type AppState struct {
	App struct {
		Version       string `json:"version"`
		EngineVersion string `json:"engineVersion"`
		Mode          string `json:"mode"`
		Platform      string `json:"platform"`
		OS            string `json:"os"`
		Lang          string `json:"lang"`
	} `json:"app"`
	Connected bool `json:"connected"`
	Revoked   bool `json:"revoked"`
	Account   struct {
		HubURL   string `json:"hubUrl"`
		HubName  string `json:"hubName"`
		Username string `json:"username"`
		IsAdmin  bool   `json:"isAdmin"`
	} `json:"account"`
	Me struct {
		RowID    string `json:"rowId"`
		DeviceID string `json:"deviceId"`
		Name     string `json:"name"`
		AutoJoin bool   `json:"autoJoin"`
	} `json:"me"`
	HubOnline   bool         `json:"hubOnline"`
	HubError    string       `json:"hubError,omitempty"`
	Engine      EngineState  `json:"engine"`
	ConfigError string       `json:"configError,omitempty"`
	Overall     Overall      `json:"overall"`
	Spaces      []SpaceView  `json:"spaces"`
	Devices     []DeviceItem `json:"devices"`
	PendingDrop []string     `json:"pendingDrop,omitempty"`
	PendingLink string       `json:"pendingLink,omitempty"`
	Approvals   []Approval   `json:"approvals"`
	Settings    SettingsView `json:"settings"`
}

type EngineState struct {
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`
}

type SettingsView struct {
	SyncRoot      string `json:"syncRoot"`
	MaxSendKbps   int    `json:"maxSendKbps"`
	MaxRecvKbps   int    `json:"maxRecvKbps"`
	Notifications bool   `json:"notifications"`
	Autostart     bool   `json:"autostart"`
	CloseToTray   bool   `json:"closeToTray"`
	ListenPort    int    `json:"listenPort"`
	MCP           string `json:"mcp"`
	Language      string `json:"language"`
}

// folderState maps engine folder state to a user facing state.
func folderState(ls *LocalSpace, fs stclient.FolderStatus, have bool, peerOnline bool) (string, float64) {
	prog := 100.0
	if fs.GlobalBytes > 0 {
		prog = float64(fs.InSyncBytes) * 100 / float64(fs.GlobalBytes)
	}
	if ls != nil && ls.Paused {
		return "paused", prog
	}
	if !have {
		return "starting", 0
	}
	switch fs.State {
	case "error":
		return "error", prog
	case "scanning", "scan-waiting":
		return "scanning", prog
	case "syncing", "sync-preparing", "sync-waiting":
		return "syncing", prog
	}
	if fs.NeedFiles+fs.NeedDeletes > 0 {
		if !peerOnline {
			return "waiting", prog
		}
		if fs.PullErrors > 0 {
			return "error", prog
		}
		return "syncing", prog
	}
	if fs.PullErrors > 0 {
		return "error", prog
	}
	return "synced", 100
}

// State builds the full UI state snapshot.
func (a *Agent) State() AppState {
	var s AppState
	running, engErr := false, ""
	if a.eng != nil {
		running, engErr = a.eng.Running()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s.App.Version = a.Version
	s.App.EngineVersion = a.engineVersion
	s.App.Mode = a.shell.Mode()
	s.App.Platform = platform.Name()
	s.App.OS = runtime.GOOS
	s.App.Lang = a.langLocked()
	s.Connected = a.cfg.LoggedIn() && !a.revoked
	s.Revoked = a.revoked
	s.Account.HubURL, s.Account.HubName, s.Account.Username, s.Account.IsAdmin = a.cfg.HubURL, a.cfg.HubName, a.cfg.Username, a.cfg.IsAdmin
	s.Me.RowID, s.Me.DeviceID, s.Me.Name = a.cfg.DeviceRowID, a.myID, a.cfg.DeviceName
	s.HubOnline, s.HubError = a.hubOnline, a.hubErr
	s.Engine = EngineState{Running: running, Error: engErr}
	s.ConfigError = a.reconErr
	s.PendingDrop = a.pendingDrop
	s.PendingLink = a.pendingLink
	s.Approvals = a.pendingApprovalsLocked()
	s.Settings = SettingsView{SyncRoot: a.cfg.SyncRoot, MaxSendKbps: a.cfg.MaxSendKbps, MaxRecvKbps: a.cfg.MaxRecvKbps,
		Notifications: a.cfg.NotificationsOn(), Autostart: a.shell.AutostartEnabled(),
		CloseToTray: a.cfg.CloseToTray == nil || *a.cfg.CloseToTray, ListenPort: a.cfg.ListenPort, MCP: a.cfg.MCPLevel(), Language: a.cfg.Language}
	s.Spaces = []SpaceView{}
	s.Devices = []DeviceItem{}

	st := a.hubState
	if st != nil && s.Connected {
		if st.Me != nil {
			s.Me.AutoJoin = st.Me.AutoJoin
		}
		rowToST := map[string]string{}
		for _, d := range st.Devices {
			rowToST[d.ID] = d.DeviceID
		}
		joinedCount := map[string]int{}
		for _, sp := range st.Spaces {
			v := SpaceView{ID: sp.ID, FolderID: sp.FolderID, Name: sp.Name, Membership: "none", Ignore: sp.Ignore,
				VersioningDays: sp.VersioningDays, CreatedAt: sp.CreatedAt, Members: []MemberView{}, Errors: []stclient.FolderError{}}
			v.Joining = a.joining[sp.FolderID]
			peerOnline := false
			for _, m := range sp.Members {
				if m.Status == hub.MemberJoined {
					joinedCount[m.DeviceID]++
				}
				mv := MemberView{DeviceRowID: m.DeviceID, Status: m.Status, Mode: m.Mode, Completion: -1}
				dv := a.peerView(st, m.DeviceID)
				mv.Name, mv.Online = dv.Name, dv.Online
				if st.Me != nil && m.DeviceID == st.Me.ID {
					mv.IsMe = true
					v.Membership, v.Mode = m.Status, m.Mode
				} else if c, ok := a.conns.Connections[rowToST[m.DeviceID]]; ok && c.Connected {
					mv.Connected = true
					if m.Status == hub.MemberJoined {
						peerOnline = true
					}
					if cp, ok := a.completion[sp.FolderID][rowToST[m.DeviceID]]; ok {
						mv.Completion = cp
					}
				}
				if ss, ok := dv.Status.Spaces[sp.FolderID]; ok {
					mv.State = ss.State
					if mv.Completion < 0 && mv.IsMe == false {
						mv.Completion = ss.Completion
					}
				}
				v.Members = append(v.Members, mv)
			}
			if ls, ok := a.cfg.Spaces[sp.FolderID]; ok && v.Membership != "none" {
				v.LocalPath, v.Paused = ls.Path, ls.Paused
				fs, have := a.folderStatus[sp.FolderID]
				v.State, v.Progress = folderState(ls, fs, have, peerOnline)
				v.GlobalBytes, v.GlobalFiles, v.NeedBytes, v.NeedFiles = fs.GlobalBytes, fs.GlobalFiles, fs.NeedBytes, fs.NeedFiles
				v.LocalChanged = fs.ReceiveOnlyChangedFiles
				v.EngineError = fs.Error
				if e := a.folderErrors[sp.FolderID]; e != nil {
					v.Errors = e
				}
			} else if v.Membership == "joined" || v.Joining {
				v.State = "starting"
			} else {
				v.State = "notHere"
				if sp.SourceID != "" {
					if cfg := a.legacyConfig(); cfg != nil {
						for _, f := range cfg.Folders {
							if f.ID == sp.SourceID {
								v.LegacyPath = f.Path
							}
						}
					}
				}
				// show the size known by other devices
				for _, m := range sp.Members {
					if ss, ok := a.peerView(st, m.DeviceID).Status.Spaces[sp.FolderID]; ok && ss.GlobalBytes > v.GlobalBytes {
						v.GlobalBytes, v.GlobalFiles = ss.GlobalBytes, ss.GlobalFiles
					}
				}
			}
			s.Spaces = append(s.Spaces, v)
		}
		for _, d := range st.Devices {
			dv := a.peerView(st, d.ID)
			item := DeviceItem{ID: d.ID, DeviceID: d.DeviceID, Name: dv.Name, Platform: dv.Platform,
				Online: dv.Online, LastSeen: dv.LastSeen, Version: dv.ClientVersion, AutoJoin: dv.AutoJoin,
				Spaces: joinedCount[d.ID]}
			if st.Me != nil && d.ID == st.Me.ID {
				item.IsMe, item.Online, item.Connected = true, true, true
			} else if c, ok := a.conns.Connections[d.DeviceID]; ok && c.Connected {
				item.Connected, item.Connection, item.Address = true, connKind(c), c.Address
				item.Online = true
			}
			s.Devices = append(s.Devices, item)
		}
		sort.SliceStable(s.Devices, func(i, j int) bool {
			if s.Devices[i].IsMe != s.Devices[j].IsMe {
				return s.Devices[i].IsMe
			}
			return s.Devices[i].Online && !s.Devices[j].Online
		})
	}

	// overall
	o := Overall{UpRate: a.upRate, DownRate: a.downRate}
	switch {
	case a.revoked:
		o.State = "revoked"
	case !s.Connected:
		o.State = "setup"
	case !running:
		o.State = "starting"
		if engErr != "" {
			o.State = "error"
		}
	default:
		o.State = "synced"
		active, paused, total := 0, 0, 0
		for _, sp := range s.Spaces {
			if sp.LocalPath == "" {
				continue
			}
			total++
			o.NeedBytes += sp.NeedBytes
			switch sp.State {
			case "error":
				o.State = "error"
			case "syncing", "scanning", "starting":
				active++
			case "paused":
				paused++
			}
		}
		if o.State != "error" {
			if active > 0 {
				o.State = "syncing"
			} else if total > 0 && paused == total {
				o.State = "paused"
			} else if !a.hubOnline && a.hubErr != "" {
				o.State = "offline"
			}
		}
	}
	o.Text = overallText(a.langLocked(), o)
	s.Overall = o
	return s
}

// peerView returns the freshest view of a device (heartbeat beats state).
func (a *Agent) peerView(st *hub.StateView, rowID string) hub.DeviceView {
	if p, ok := a.peers[rowID]; ok {
		for _, d := range st.Devices { // name/autojoin come from state (authoritative)
			if d.ID == rowID {
				p.Name, p.AutoJoin = d.Name, d.AutoJoin
			}
		}
		return p
	}
	for _, d := range st.Devices {
		if d.ID == rowID {
			return d
		}
	}
	return hub.DeviceView{Name: i18n.T(a.langLocked(), "未知设备")}
}

// Activity returns recent file activity, newest first.
func (a *Agent) Activity(folderID string, limit int) []Activity {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Activity{}
	for i := len(a.activity) - 1; i >= 0 && len(out) < limit; i-- {
		if folderID == "" || a.activity[i].FolderID == folderID {
			out = append(out, a.activity[i])
		}
	}
	return out
}
