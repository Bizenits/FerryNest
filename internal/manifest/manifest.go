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
	canInclude := opt.Matcher != nil && opt.Matcher.hasIncludes()
	out := Manifest{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if p == root {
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
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		e := Entry{Path: rel, ModTime: info.ModTime().UnixNano(), Mode: uint32(info.Mode().Perm())}
		switch {
		case d.IsDir():
			e.Dir, e.ModTime = true, 0 // directory times change with their content: not tracked
		case info.Mode()&fs.ModeSymlink != 0:
			target, lerr := os.Readlink(p)
			if lerr != nil {
				return nil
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
					return nil
				}
				e.SHA256 = h
			}
		default:
			return nil // devices, sockets…: not synced
		}
		out[rel] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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
