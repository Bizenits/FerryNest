// Package manifest lists the content of a synced folder: every file the
// sync engine would sync, with size, modification time, permissions and
// (optionally) its SHA-256. It is used by the agent guard to notice changes
// with cheap stat-only walks, and to compute a content digest of a space
// that can be compared between computers.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Entry describes one file, directory or symbolic link.
type Entry struct {
	Path    string `json:"p"`           // relative, slash separated
	Dir     bool   `json:"d,omitempty"` // directory
	Link    string `json:"l,omitempty"` // symlink target (symlinks only)
	Size    int64  `json:"s,omitempty"`
	ModTime int64  `json:"t,omitempty"` // unix nanoseconds
	Mode    uint32 `json:"m,omitempty"` // permission bits
	SHA256  string `json:"h,omitempty"` // hex; empty when not hashed
}

// IsFile reports a regular file (not a directory or symlink).
func (e Entry) IsFile() bool { return !e.Dir && e.Link == "" }

// SameStat reports whether two entries look identical without reading
// content (type, size, modification time, permissions, link target).
func (e Entry) SameStat(o Entry) bool {
	return e.Dir == o.Dir && e.Link == o.Link && e.Size == o.Size && e.ModTime == o.ModTime && e.Mode == o.Mode
}

// Manifest maps relative paths to entries.
type Manifest map[string]Entry

// Files counts regular files and symlinks.
func (m Manifest) Files() int {
	n := 0
	for _, e := range m {
		if !e.Dir {
			n++
		}
	}
	return n
}

// Bytes is the total size of all files.
func (m Manifest) Bytes() int64 {
	var n int64
	for _, e := range m {
		if !e.Dir {
			n += e.Size
		}
	}
	return n
}

// Sorted returns the entries ordered by path.
func (m Manifest) Sorted() []Entry {
	out := make([]Entry, 0, len(m))
	for _, e := range m {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Options control a walk.
type Options struct {
	Matcher *Matcher // nil: only Syncthing's internal files are skipped
	// Cache is a previous manifest of the same folder. When a file's size,
	// modification time and permissions are unchanged its hash is taken
	// from the cache instead of reading the file again.
	Cache Manifest
	// Hash reads files to compute SHA-256 (cached hashes are always reused).
	Hash bool
	// HashLimit: files larger than this are not hashed (0 = no limit).
	HashLimit int64
}

// ErrNoRoot is returned when the folder itself does not exist.
var ErrNoRoot = errors.New("folder does not exist")

// Walk lists root. Unreadable files and directories are skipped.
func Walk(root string, opt Options) (Manifest, error) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, ErrNoRoot
	}
	out := Manifest{}
	return out, walkInto(root, root, opt, out)
}

// Refresh returns cur updated for directories whose direct content changed
// (relative, slash separated, "" = the root): what a full Walk would return
// when nothing changed elsewhere. Each directory is read without
// descending, except into subdirectories that are new there; children that
// are gone take their whole subtree with them. cur is not modified.
func Refresh(root string, cur Manifest, dirs []string, opt Options) (Manifest, error) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, ErrNoRoot
	}
	out := make(Manifest, len(cur))
	for p, e := range cur {
		out[p] = e
	}
	if len(dirs) == 0 {
		return out, nil
	}
	set := map[string]bool{}
	for _, d := range dirs {
		d = strings.Trim(path.Clean("/"+filepath.ToSlash(d)), "/")
		set[d] = true
	}
	// what cur knew directly inside each changed directory
	old := map[string][]string{}
	for p := range cur {
		if par := parentDir(p); set[par] {
			old[par] = append(old[par], p)
		}
	}
	canInclude := opt.Matcher != nil && opt.Matcher.hasIncludes()
	gone := map[string]bool{} // directories whose subtree goes
	removeTree := func(p string) {
		if e, ok := out[p]; ok && !e.Dir {
			delete(out, p)
			return
		}
		delete(out, p)
		gone[p] = true
	}
	list := make([]string, 0, len(set))
	for d := range set {
		list = append(list, d)
	}
	sort.Strings(list) // parents first
	for _, d := range list {
		if skippedDir(d, opt.Matcher, canInclude) {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(d))
		ents, err := os.ReadDir(abs)
		if err != nil {
			info, serr := os.Lstat(abs)
			switch {
			case serr == nil && info.IsDir():
				// unreadable now: keep what was known
			case serr == nil:
				gone[d] = true // no longer a directory: its parent lists d itself
			default:
				removeTree(d) // gone
			}
			continue
		}
		here := map[string]bool{}
		for _, de := range ents {
			rel := de.Name()
			if d != "" {
				rel = d + "/" + rel
			}
			here[rel] = true
			p := filepath.Join(abs, de.Name())
			if opt.Matcher.Ignored(rel) {
				removeTree(rel)
				if de.IsDir() && canInclude && !IsInternal(rel) {
					dropBelow(out, rel) // now, as the walk adds entries there
					delete(gone, rel)
					if err := walkInto(root, p, opt, out); err != nil {
						return nil, err
					}
				}
				continue
			}
			e, ok := entryFor(p, rel, de, opt)
			prev, had := out[rel]
			if !ok {
				removeTree(rel)
				continue
			}
			if had && prev.Dir != e.Dir {
				removeTree(rel)
				had = false
			}
			out[rel] = e
			if e.Dir && !had {
				// new directory: everything inside is new as well
				if err := walkInto(root, p, opt, out); err != nil {
					return nil, err
				}
			}
		}
		for _, p := range old[d] {
			if !here[p] {
				removeTree(p)
			}
		}
	}
	if len(gone) > 0 {
		for q := range out {
			for x := parentDir(q); x != ""; x = parentDir(x) {
				if gone[x] {
					delete(out, q)
					break
				}
			}
		}
	}
	return out, nil
}

// skippedDir reports whether d or one of its parents is ignored in a way
// that a walk does not descend into.
func skippedDir(d string, m *Matcher, canInclude bool) bool {
	for x := d; x != ""; x = parentDir(x) {
		if m.Ignored(x) && (!canInclude || IsInternal(x)) {
			return true
		}
	}
	return false
}

func parentDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// dropBelow drops everything below directory p.
func dropBelow(m Manifest, p string) {
	pre := p + "/"
	for q := range m {
		if strings.HasPrefix(q, pre) {
			delete(m, q)
		}
	}
}

func walkInto(root, start string, opt Options, out Manifest) error {
	canInclude := opt.Matcher != nil && opt.Matcher.hasIncludes()
	return filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if p == start {
			return err
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if opt.Matcher.Ignored(rel) {
			if d.IsDir() && (!canInclude || IsInternal(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		if e, ok := entryFor(p, rel, d, opt); ok {
			out[rel] = e
		}
		return nil
	})
}

// entryFor describes one directory entry; ok is false for what is not
// synced (devices, sockets) or could not be read.
func entryFor(p, rel string, d fs.DirEntry, opt Options) (Entry, bool) {
	info, ierr := d.Info()
	if ierr != nil {
		return Entry{}, false
	}
	e := Entry{Path: rel, ModTime: info.ModTime().UnixNano(), Mode: uint32(info.Mode().Perm())}
	switch {
	case d.IsDir():
		e.Dir, e.ModTime = true, 0 // directory times change with their content: not tracked
	case info.Mode()&fs.ModeSymlink != 0:
		target, lerr := os.Readlink(p)
		if lerr != nil {
			return Entry{}, false
		}
		e.Link, e.Size, e.ModTime = filepath.ToSlash(target), int64(len(target)), 0
		e.SHA256 = hashString(e.Link)
	case info.Mode().IsRegular():
		e.Size = info.Size()
		if c, ok := opt.Cache[rel]; ok && c.SHA256 != "" && c.SameStat(e) {
			e.SHA256 = c.SHA256
		} else if opt.Hash && (opt.HashLimit <= 0 || e.Size <= opt.HashLimit) {
			h, herr := HashFile(p)
			if herr != nil {
				return Entry{}, false
			}
			e.SHA256 = h
		}
	default:
		return Entry{}, false
	}
	return e, true
}

func (m *Matcher) hasIncludes() bool {
	for _, r := range m.rules {
		if r.include {
			return true
		}
	}
	return false
}

// HashFile returns the hex SHA-256 of a file.
func HashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ErrNotHashed is returned by Digest when a file has no hash.
var ErrNotHashed = errors.New("manifest has files without hash")

// Digest is a fingerprint of the synced content of a folder: SHA-256 over
// the sorted lines "path\0size\0sha256\n" of all files and symlinks.
// Directories, times and permissions are not part of it, so two computers
// with the same files have the same digest.
func Digest(m Manifest) (string, error) {
	h := sha256.New()
	for _, e := range m.Sorted() {
		if e.Dir {
			continue
		}
		if e.SHA256 == "" {
			return "", ErrNotHashed
		}
		_, _ = io.WriteString(h, e.Path+"\x00"+strconv.FormatInt(e.Size, 10)+"\x00"+e.SHA256+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Change is the difference between two manifests.
type Change struct {
	Added    []Entry
	Modified []Entry // new state
	Deleted  []Entry // old state
}

// Empty reports no difference.
func (c Change) Empty() bool { return len(c.Added)+len(c.Modified)+len(c.Deleted) == 0 }

// DeletedFiles counts deleted files and symlinks (not directories).
func (c Change) DeletedFiles() int {
	n := 0
	for _, e := range c.Deleted {
		if !e.Dir {
			n++
		}
	}
	return n
}

// Paths returns every changed path, sorted.
func (c Change) Paths() []string {
	var out []string
	for _, l := range [][]Entry{c.Added, c.Modified, c.Deleted} {
		for _, e := range l {
			out = append(out, e.Path)
		}
	}
	sort.Strings(out)
	return out
}

// Compare lists what changed from old to cur. With byContent, entries whose
// hashes are known on both sides are compared by content; otherwise by
// stat (size, time, permissions).
func Compare(old, cur Manifest, byContent bool) Change {
	var c Change
	for p, e := range cur {
		o, ok := old[p]
		switch {
		case !ok:
			c.Added = append(c.Added, e)
		case byContent && e.Dir == o.Dir && e.SHA256 != "" && o.SHA256 != "":
			if e.SHA256 != o.SHA256 || e.Link != o.Link {
				c.Modified = append(c.Modified, e)
			}
		case !e.SameStat(o):
			c.Modified = append(c.Modified, e)
		}
	}
	for p, o := range old {
		if _, ok := cur[p]; !ok {
			c.Deleted = append(c.Deleted, o)
		}
	}
	for _, l := range []*[]Entry{&c.Added, &c.Modified, &c.Deleted} {
		sort.Slice(*l, func(i, j int) bool { return (*l)[i].Path < (*l)[j].Path })
	}
	return c
}

// Under reports whether p equals one of prefixes or lies below one of them.
// An empty list matches everything.
func Under(p string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, x := range prefixes {
		x = strings.Trim(filepath.ToSlash(x), "/")
		if x == "" || p == x || strings.HasPrefix(p, x+"/") {
			return true
		}
	}
	return false
}
