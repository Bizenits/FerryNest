package agent

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/platform"
	"github.com/Bizenits/FerryNest/internal/stclient"
)

const historyLen = 90 // samples of 2 s = 3 minutes

// RatePoint is one sample of the transfer speed chart.
type RatePoint struct {
	T    int64 `json:"t"`
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

type needSample struct {
	bytes int64
	at    time.Time
}

// updateFolderRatesLocked estimates how fast each space is catching up
// (download into this computer) from the shrinking "need" bytes.
func (a *Agent) updateFolderRatesLocked(statuses map[string]stclient.FolderStatus) {
	now := time.Now()
	for id, fs := range statuses {
		prev, ok := a.lastNeed[id]
		a.lastNeed[id] = needSample{fs.NeedBytes, now}
		if !ok || fs.NeedBytes == 0 {
			if fs.NeedBytes == 0 {
				a.folderRate[id] = 0
			}
			continue
		}
		dt := now.Sub(prev.at).Seconds()
		if dt <= 0 {
			continue
		}
		r := float64(prev.bytes-fs.NeedBytes) / dt
		if r < 0 {
			r = 0
		}
		// exponential smoothing so the ETA does not jump around
		a.folderRate[id] = 0.6*a.folderRate[id] + 0.4*r
	}
	for id := range a.folderRate {
		if _, ok := statuses[id]; !ok {
			delete(a.folderRate, id)
			delete(a.lastNeed, id)
		}
	}
}

// eta returns seconds left, or -1 when unknown.
func eta(need int64, rate float64) int {
	if need <= 0 {
		return 0
	}
	if rate < 1024 {
		return -1
	}
	s := float64(need) / rate
	if s > 7*86400 {
		return -1
	}
	return int(math.Ceil(s))
}

// slowStatusLoop refreshes things that are too expensive for every status
// tick: free disk space, conflict counts, engine network errors.
//
// Conflict counts come from the file list kept for the sync check (see
// computeDigest), so no folder is listed for them; only a small folder
// that has no such list yet is listed, every 10th round.
func (a *Agent) slowStatusLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	tick := 0
	for {
		a.refreshSlowStatus(ctx, tick%10 == 0)
		tick++
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *Agent) refreshSlowStatus(ctx context.Context, withConflicts bool) {
	a.mu.Lock()
	paths := map[string]string{}
	files := map[string]int64{}
	for id, ls := range a.cfg.Spaces {
		paths[id] = ls.Path
		files[id] = a.folderStatus[id].LocalFiles
	}
	conflicts := map[string]int{}
	for id, n := range a.conflicts {
		conflicts[id] = n
	}
	a.mu.Unlock()
	disk := map[string][2]uint64{}
	for id, p := range paths {
		if free, total, err := platform.DiskFree(p); err == nil {
			disk[id] = [2]uint64{free, total}
		}
		if n, ok := a.digestConflicts(id); ok {
			conflicts[id] = n
		} else if withConflicts && files[id] <= smallFolderFiles {
			conflicts[id] = countConflicts(p, smallFolderFiles*2)
		}
	}
	for id := range conflicts {
		if _, ok := paths[id]; !ok {
			delete(conflicts, id)
		}
	}
	var netErrs []string
	if st := a.client(); st != nil {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		if ns, err := st.NetStatus(c); err == nil {
			for addr, l := range ns.ConnectionServiceStatus {
				if l.Error != nil && *l.Error != "" && !strings.HasPrefix(addr, "relay://") && !strings.HasPrefix(addr, "dynamic+") {
					netErrs = append(netErrs, addr+": "+*l.Error)
				}
			}
		}
		cancel()
	}
	sort.Strings(netErrs)
	a.mu.Lock()
	a.disk = disk
	a.conflicts = conflicts
	a.netErrors = netErrs
	a.mu.Unlock()
}

// smallFolderFiles: folders up to this size may be listed to count
// conflicts before their sync-check list exists.
const smallFolderFiles = 20000

// countConflicts counts ".sync-conflict-" files (bounded walk).
func countConflicts(root string, limit int) int {
	n, seen := 0, 0
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		seen++
		if seen > limit {
			return filepath.SkipAll
		}
		if d.IsDir() {
			switch d.Name() {
			case ".stversions", ".git", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.Contains(d.Name(), ".sync-conflict-") {
			n++
		}
		return nil
	})
	return n
}

// HealthItem is one line of the health check list.
type HealthItem struct {
	ID     string `json:"id"`
	Level  string `json:"level"` // ok | info | warn | error
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Route  string `json:"route,omitempty"` // where to fix it: "space/<id>", "devices", "settings"
}

const lowDiskBytes = 2 << 30 // 2 GB

// healthLocked builds the health checks shown on the overview page.
func (a *Agent) healthLocked(s *AppState, running bool, engErr string) []HealthItem {
	lang := a.langLocked()
	T := func(m string) string { return i18n.T(lang, m) }
	Tf := func(f string, args ...any) string { return i18n.Tf(lang, f, args...) }
	var out []HealthItem
	add := func(id, level, title, detail, route string) {
		out = append(out, HealthItem{ID: id, Level: level, Title: title, Detail: detail, Route: route})
	}

	// engine
	if running {
		add("engine", "ok", T("同步引擎运行正常"), "Syncthing "+a.engineVersion, "")
	} else if engErr != "" {
		d := engErr + T("（正在自动重试）")
		if a.mac.Applicable {
			d += T("。如果是从其它电脑拷贝或刚下载的，请在「设置」中点「一键修复」")
		}
		add("engine", "error", T("同步引擎异常"), d, "settings")
	} else {
		add("engine", "info", T("同步引擎正在启动"), "", "")
	}

	if a.mac.Needed() {
		add("mac", "warn", T("macOS 可能会阻止 FerryNest 的组件运行"), T("这个应用是下载或从其它电脑拷贝来的，签名对这台 Mac 无效。在「设置」中点「一键修复」即可"), "settings")
	}

	// server
	switch {
	case a.hubOnline:
		d := ""
		if a.hubRTT > 0 {
			d = Tf("延迟 %d 毫秒", a.hubRTT.Milliseconds())
		}
		if a.cfg.LANHost {
			d = strings.TrimSpace(T("本机就是局域网主机") + " · " + d)
		}
		add("hub", "ok", Tf("已连接服务器「%s」", a.cfg.HubName), d, "")
	default:
		add("hub", "warn", T("暂时无法连接服务器"), T("已配对的电脑之间仍会继续同步；服务器恢复后自动重连"), "settings")
	}

	if a.hubOnline && insecureHub(a.cfg.HubURL) {
		add("hub-http", "warn", T("到服务器的连接没有加密（HTTP）"), T("文件本身始终端到端加密，但登录信息可能被别人看到。请给服务器配置域名和 HTTPS，再用新地址重新连接"), "settings")
	}

	// trust between computers (trust.go)
	if n := len(a.waiting); n > 0 {
		add("confirm", "warn", Tf("%d 台新电脑等待你确认", n), T("确认之前，这台电脑不会和它们同步"), "devices")
	}
	if s.Me.Unconfirmed {
		add("unconfirmed", "warn", T("这台电脑还没有被确认"), T("请在另一台已连接的电脑上打开 FerryNest，点“是我的电脑”。确认之前不会同步文件"), "devices")
	}

	// devices
	peers, connected := 0, 0
	var offline []string
	for _, d := range s.Devices {
		if d.IsMe || d.Unconfirmed {
			continue
		}
		peers++
		if d.Connected {
			connected++
		} else {
			offline = append(offline, d.Name)
		}
	}
	switch {
	case peers == 0:
		add("devices", "info", T("目前只有这台电脑"), T("添加其它电脑后，文件会自动在它们之间同步"), "devices")
	case connected == peers:
		add("devices", "ok", Tf("%d 台电脑全部已连接", peers), "", "devices")
	default:
		lvl := "warn"
		if connected > 0 {
			lvl = "info"
		}
		add("devices", lvl, Tf("%d/%d 台电脑已连接", connected, peers), Tf("未连接：%s", strings.Join(offline, "、")), "devices")
	}
	relayed := []string{}
	for _, d := range s.Devices {
		if d.Connected && d.Connection == "relay" {
			relayed = append(relayed, d.Name)
		}
	}
	if len(relayed) > 0 {
		add("relay", "info", Tf("%s 通过中继传输", strings.Join(relayed, "、")), T("速度受服务器带宽限制。在路由器上开启 UPnP，或两台电脑都装上 Tailscale 等组网工具，可以走直连"), "devices")
	}

	// spaces
	for _, sp := range s.Spaces {
		if sp.LocalPath == "" {
			continue
		}
		route := "space/" + sp.ID
		switch {
		case sp.MoveError != "":
			add("move-"+sp.ID, "error", Tf("「%s」更改位置失败", sp.Name), sp.MoveError, route)
		case sp.Moving:
			add("move-"+sp.ID, "info", Tf("「%s」正在移动到新位置", sp.Name), sp.LocalPath, route)
		case sp.EngineError != "":
			add("space-"+sp.ID, "error", Tf("「%s」无法同步", sp.Name), sp.EngineError, route)
		case len(sp.Errors) > 0:
			add("space-"+sp.ID, "error", Tf("「%s」有 %d 个文件同步失败", sp.Name, len(sp.Errors)), sp.Errors[0].Path+"："+sp.Errors[0].Error, route)
		case sp.State == "waiting":
			add("space-"+sp.ID, "warn", Tf("「%s」等待其它电脑上线", sp.Name), Tf("还有 %s 需要从离线的电脑获取", humanBytes(sp.NeedBytes)), route)
		}
		if sp.LocalChanged > 0 {
			add("local-"+sp.ID, "warn", Tf("「%s」有 %d 处本机修改未同步出去", sp.Name, sp.LocalChanged), T("这个空间在本机是“仅下载”模式"), route)
		}
		if sp.Conflicts > 0 {
			add("conflict-"+sp.ID, "warn", Tf("「%s」有 %d 个冲突文件", sp.Name, sp.Conflicts), T("同一个文件在两台电脑上同时被修改，两个版本都保留了，请选择要保留哪个"), route)
		}
		if len(sp.SuggestIgnore) > 0 {
			add("ignore-"+sp.ID, "warn", Tf("「%s」正在同步 %d 个依赖或 Git 仓库文件", sp.Name, sp.SuggestFiles), T("这些文件每台电脑会各自生成，同步它们会占用大量 CPU 和磁盘。打开空间可以一键排除"), route)
		}
		if sp.DiskTotal > 0 && (sp.DiskFree < lowDiskBytes || (sp.DiskFree*100/sp.DiskTotal) < 3) {
			lvl := "warn"
			if sp.DiskFree < uint64(max(sp.NeedBytes, 0)) {
				lvl = "error"
			}
			add("disk-"+sp.ID, lvl, Tf("「%s」所在磁盘空间不足", sp.Name), Tf("剩余 %s", humanBytes(int64(sp.DiskFree))), route)
		}
	}
	syncing, errored := 0, 0
	for _, it := range out {
		if strings.HasPrefix(it.ID, "space-") && it.Level == "error" {
			errored++
		}
	}
	for _, sp := range s.Spaces {
		if sp.LocalPath != "" && (sp.State == "syncing" || sp.State == "scanning") {
			syncing++
		}
	}
	if errored == 0 && syncing == 0 {
		n := 0
		for _, sp := range s.Spaces {
			if sp.LocalPath != "" {
				n++
			}
		}
		if n > 0 {
			add("spaces", "ok", Tf("%d 个空间都已同步", n), "", "spaces")
		}
	}

	// network
	for i, e := range a.netErrors {
		add(fmt.Sprintf("listen-%d", i), "warn", T("同步端口无法监听"), e, "settings")
	}
	var proxies []string
	for _, ifc := range a.ifaces {
		if ifc.Kind == "proxy" {
			proxies = append(proxies, ifc.Label)
		}
	}
	if len(proxies) > 0 {
		add("proxy", "info", Tf("检测到代理软件的虚拟网卡（%s）", strings.Join(proxies, "、")), T("已自动忽略，不会通过它同步。如果电脑之间连不上，请在代理规则里让局域网地址直连"), "")
	}

	sort.SliceStable(out, func(i, j int) bool { return levelRank(out[i].Level) < levelRank(out[j].Level) })
	return out
}

func levelRank(l string) int {
	switch l {
	case "error":
		return 0
	case "warn":
		return 1
	case "info":
		return 2
	}
	return 3
}
