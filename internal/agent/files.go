package agent

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/platform"
)

// ---- history (versions) ----

type VersionedFile struct {
	Path     string        `json:"path"`
	Versions []VersionItem `json:"versions"`
	Latest   time.Time     `json:"latest"`
	Deleted  bool          `json:"deleted"`
}

type VersionItem struct {
	VersionTime time.Time `json:"versionTime"`
	ModTime     time.Time `json:"modTime"`
	Size        int64     `json:"size"`
	// Source: "syncthing" (replaced by another computer's change) or
	// "guard" (kept by the agent guard on this computer; Generation says
	// which recorded state holds it).
	Source     string `json:"source"`
	Generation string `json:"generation,omitempty"`
}

func (a *Agent) Versions(ctx context.Context, id string) ([]VersionedFile, error) {
	sp, _ := a.findSpace(id)
	st := a.client()
	if sp == nil || st == nil {
		return nil, uerr("空间未在本机同步")
	}
	root := a.LocalPath(id)
	vs, err := st.Versions(ctx, sp.FolderID)
	if err != nil {
		return nil, err
	}
	byPath := map[string]*VersionedFile{}
	for p, list := range vs {
		vf := &VersionedFile{Path: p}
		for _, v := range list {
			vf.Versions = append(vf.Versions, VersionItem{VersionTime: v.VersionTime, ModTime: v.ModTime, Size: v.Size, Source: "syncthing"})
		}
		byPath[p] = vf
	}
	a.guardVersions(sp.FolderID, byPath)
	out := make([]VersionedFile, 0, len(byPath))
	for _, vfp := range byPath {
		vf := *vfp
		for _, v := range vf.Versions {
			if v.VersionTime.After(vf.Latest) {
				vf.Latest = v.VersionTime
			}
		}
		sort.Slice(vf.Versions, func(i, j int) bool { return vf.Versions[i].VersionTime.After(vf.Versions[j].VersionTime) })
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(vf.Path))); err != nil {
			vf.Deleted = true
		}
		out = append(out, vf)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Latest.After(out[j].Latest) })
	if len(out) > 2000 {
		out = out[:2000]
	}
	return out, nil
}

func (a *Agent) RestoreVersion(ctx context.Context, id, path string, versionTime time.Time) error {
	sp, _ := a.findSpace(id)
	st := a.client()
	if sp == nil || st == nil {
		return uerr("空间未在本机同步")
	}
	res, err := st.RestoreVersions(ctx, sp.FolderID, map[string]time.Time{path: versionTime})
	if err != nil {
		return err
	}
	if msg := res[path]; msg != "" {
		return uerr("恢复失败：%s", msg)
	}
	return nil
}

// ---- conflicts ----

var conflictRe = regexp.MustCompile(`^(.*)\.sync-conflict-(\d{8})-(\d{6})-([A-Z0-9]{7})(.*)$`)

type Conflict struct {
	Path           string    `json:"path"`     // conflict copy, relative
	Original       string    `json:"original"` // relative
	Size           int64     `json:"size"`
	ModTime        time.Time `json:"modTime"`
	OriginalExists bool      `json:"originalExists"`
	OriginalSize   int64     `json:"originalSize"`
	OriginalMod    time.Time `json:"originalModTime"`
	Device         string    `json:"device"`
}

func (a *Agent) Conflicts(id string) ([]Conflict, error) {
	root := a.LocalPath(id)
	if root == "" {
		return nil, uerr("空间未在本机同步")
	}
	devNames := a.deviceShortNames()
	out := []Conflict{}
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n++
		if n > 300000 || len(out) >= 500 {
			return filepath.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (name == ".stversions" || name == ".stfolder" || name == "node_modules" || name == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		m := conflictRe.FindStringSubmatch(name)
		if m == nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		origName := m[1] + m[5]
		orig := filepath.Join(filepath.Dir(p), origName)
		info, _ := d.Info()
		c := Conflict{Path: filepath.ToSlash(rel), Original: filepath.ToSlash(filepath.Join(filepath.Dir(rel), origName)), Device: m[4]}
		if n, ok := devNames[m[4]]; ok {
			c.Device = n
		}
		if info != nil {
			c.Size, c.ModTime = info.Size(), info.ModTime()
		}
		if oi, err := os.Stat(orig); err == nil {
			c.OriginalExists, c.OriginalSize, c.OriginalMod = true, oi.Size(), oi.ModTime()
		}
		out = append(out, c)
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	return out, nil
}

func (a *Agent) deviceShortNames() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]string{}
	if a.hubState != nil {
		for _, d := range a.hubState.Devices {
			if len(d.DeviceID) >= 7 {
				out[d.DeviceID[:7]] = d.Name
			}
		}
	}
	return out
}

// ResolveConflict keeps one version. The discarded file is moved into the
// version history (.stversions) so it can still be recovered.
func (a *Agent) ResolveConflict(id, conflictPath, keep string) error {
	root := a.LocalPath(id)
	if root == "" {
		return uerr("空间未在本机同步")
	}
	cp := filepath.Join(root, filepath.FromSlash(conflictPath))
	if !isUnder(cp, root) {
		return uerr("无效的路径")
	}
	m := conflictRe.FindStringSubmatch(filepath.Base(cp))
	if m == nil {
		return uerr("不是冲突文件")
	}
	orig := filepath.Join(filepath.Dir(cp), m[1]+m[5])
	switch keep {
	case "conflict":
		if _, err := os.Stat(orig); err == nil {
			if err := archive(root, orig); err != nil {
				return err
			}
		}
		if err := os.Rename(cp, orig); err != nil {
			return uerr("操作失败：%v", err)
		}
	case "original":
		if err := archive(root, cp); err != nil {
			return err
		}
	case "both": // keep both: rename the copy to a friendly name
		ext := m[5]
		base := m[1]
		for i := 2; i < 100; i++ {
			np := filepath.Join(filepath.Dir(cp), base+" ("+i18n.Tf(i18n.App(), "冲突副本 %d", i)+")"+ext)
			if _, err := os.Stat(np); os.IsNotExist(err) {
				return os.Rename(cp, np)
			}
		}
		return uerr("无法重命名")
	default:
		return uerr("无效的操作")
	}
	return nil
}

func itoa(i int) string { return strconv.Itoa(i) }

// archive moves a file into .stversions using Syncthing's naming so it
// shows up in the history view.
func archive(root, file string) error {
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return err
	}
	ext := filepath.Ext(rel)
	name := strings.TrimSuffix(rel, ext) + "~" + time.Now().Format("20060102-150405") + ext
	dst := filepath.Join(root, ".stversions", name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(file, dst); err != nil {
		return uerr("操作失败：%v", err)
	}
	return nil
}

// ---- file system browser (headless mode / fallback picker) ----

type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type DirListing struct {
	Path    string     `json:"path"`
	Parent  string     `json:"parent"`
	Entries []DirEntry `json:"entries"`
	Places  []DirEntry `json:"places"`
}

func (a *Agent) ListDir(path string) (*DirListing, error) {
	home := platform.HomeDir()
	if path == "" {
		path = home
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, uerr("无法读取文件夹：%v", err)
	}
	l := &DirListing{Path: path, Entries: []DirEntry{}}
	if parent := filepath.Dir(path); parent != path {
		l.Parent = parent
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "$") {
			continue
		}
		l.Entries = append(l.Entries, DirEntry{Name: e.Name(), Path: filepath.Join(path, e.Name())})
	}
	sort.Slice(l.Entries, func(i, j int) bool { return strings.ToLower(l.Entries[i].Name) < strings.ToLower(l.Entries[j].Name) })
	l.Places = []DirEntry{{Name: i18n.T(i18n.App(), "主目录"), Path: home}}
	for _, n := range []struct{ label, dir string }{{"桌面", "Desktop"}, {"文稿", "Documents"}, {"下载", "Downloads"}, {"项目", "Projects"}, {"代码", "code"}} {
		p := filepath.Join(home, n.dir)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			l.Places = append(l.Places, DirEntry{Name: i18n.T(i18n.App(), n.label), Path: p})
		}
	}
	if runtime.GOOS == "windows" {
		for c := 'C'; c <= 'Z'; c++ {
			d := string(c) + `:\`
			if _, err := os.Stat(d); err == nil {
				l.Places = append(l.Places, DirEntry{Name: i18n.Tf(i18n.App(), "%s 盘", string(c)), Path: d})
			}
		}
	}
	return l, nil
}
