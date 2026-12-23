// Package watch tells which directories of a folder tree changed, using the
// operating system's change notifications (FSEvents, inotify,
// ReadDirectoryChangesW) instead of listing the whole tree again and again.
package watch

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/syncthing/notify"
)

// bufSize: notifications are dropped when this many wait unread. Before
// that happens, the watcher asks for a full listing instead.
const bufSize = 1 << 16

// MaxDirs: with more changed directories than this, a full listing is
// cheaper than many partial ones.
var MaxDirs = 2000

// Watcher collects changed directories below a root.
type Watcher struct {
	roots []string // root, and root with symlinks resolved (events use either)
	skip  func(rel string) bool
	c     chan notify.EventInfo
	sig   chan struct{}
	done  chan struct{}
	once  sync.Once

	mu   sync.Mutex
	dirs map[string]bool
	full bool
}

// Start watches root recursively. skip(rel) drops events of paths that
// never matter (temporary files, internal folders). It fails when the
// system cannot watch the tree (e.g. Linux inotify watch limit reached);
// callers then fall back to listing the tree periodically.
func Start(root string, skip func(rel string) bool) (*Watcher, error) {
	if !supported {
		return nil, errors.New("file notifications are not available in this build")
	}
	w := &Watcher{roots: []string{filepath.Clean(root)}, skip: skip,
		c: make(chan notify.EventInfo, bufSize), sig: make(chan struct{}, 1), done: make(chan struct{}),
		dirs: map[string]bool{}}
	if r, err := filepath.EvalSymlinks(root); err == nil && r != w.roots[0] {
		w.roots = append(w.roots, r)
	}
	if err := notify.Watch(filepath.Join(root, "..."), w.c, notify.All); err != nil {
		return nil, err
	}
	go w.loop()
	return w, nil
}

func (w *Watcher) loop() {
	for {
		select {
		case <-w.done:
			return
		case ev := <-w.c:
			if len(w.c) > bufSize*3/4 {
				// close to dropping notifications: list everything
				w.mu.Lock()
				w.full = true
				w.mu.Unlock()
			}
			w.add(ev.Path())
		}
	}
}

func (w *Watcher) add(p string) {
	rel, ok := "", false
	for _, r := range w.roots {
		if x, err := filepath.Rel(r, p); err == nil && x != ".." && !strings.HasPrefix(x, ".."+string(filepath.Separator)) {
			rel, ok = filepath.ToSlash(x), true
			break
		}
	}
	if !ok {
		return
	}
	if rel == "." {
		rel = ""
	}
	if rel != "" && w.skip != nil && w.skip(rel) {
		return
	}
	dir := ""
	if rel != "" {
		if dir = path.Dir(rel); dir == "." {
			dir = ""
		}
	}
	w.mu.Lock()
	if len(w.dirs) >= MaxDirs {
		w.full = true
	} else {
		w.dirs[dir] = true
	}
	w.mu.Unlock()
	select {
	case w.sig <- struct{}{}:
	default:
	}
}

// Changed is signaled when something changed since the last Take.
func (w *Watcher) Changed() <-chan struct{} { return w.sig }

// Take returns the directories whose direct content changed since the last
// call (relative, slash separated, "" = the root). full: list everything
// instead (too many changes to track one by one).
func (w *Watcher) Take() (dirs []string, full bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	full = w.full
	if !full {
		for d := range w.dirs {
			dirs = append(dirs, d)
		}
	}
	w.dirs, w.full = map[string]bool{}, false
	return dirs, full
}

// Pending reports whether changes are waiting to be taken.
func (w *Watcher) Pending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.full || len(w.dirs) > 0
}

// Close stops watching.
func (w *Watcher) Close() {
	w.once.Do(func() {
		notify.Stop(w.c)
		close(w.done)
	})
}
