package guard

import (
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/manifest"
)

// Origins of a generation.
const (
	OriginAuto          = "auto"           // recorded by the guard loop after a change
	OriginUser          = "user"           // checkpoint made in the FerryNest app
	OriginBeforeRestore = "before-restore" // state just before a restore (undo point)
	OriginBrake         = "brake"          // state when the delete brake held a batch
	OriginAgentPrefix   = "agent:"         // checkpoint made by an AI agent: agent:<name>
)

// Limits bound what a guard keeps.
type Limits struct {
	MaxFileSize    int64         // larger files are tracked but not stored
	Quota          int64         // bytes of stored content per space
	KeepAuto       time.Duration // unlabeled generations
	MaxGenerations int
	KeepLabeled    time.Duration // labeled checkpoints
}

// DefaultLimits: 64 MB per file, 5 GB per space, 7 days (at most 300
// generations), labeled checkpoints 30 days.
var DefaultLimits = Limits{MaxFileSize: 64 << 20, Quota: 5 << 30, KeepAuto: 7 * 24 * time.Hour,
	MaxGenerations: 300, KeepLabeled: 30 * 24 * time.Hour}

// Generation is one recorded state of a space.
type Generation struct {
	ID          string    `json:"id"`
	Time        time.Time `json:"time"`
	Label       string    `json:"label,omitempty"`
	Origin      string    `json:"origin"`
	Files       int       `json:"files"`
	Bytes       int64     `json:"bytes"`
	Added       int       `json:"added"`
	Modified    int       `json:"modified"`
	Deleted     int       `json:"deleted"`
	Unprotected int       `json:"unprotected"` // files whose content is not stored
}

// Checkpoint reports whether the generation is a labeled checkpoint.
func (g Generation) Checkpoint() bool { return g.Label != "" }

// Store is the content-addressed store of one space:
//
//	objects/<ab>/<sha256>    file contents
//	gens/<id>.json           generation metadata
//	gens/<id>.m.gz           full manifest (gzip JSON)
//	gens/<id>.d.gz           entries added or modified in that generation
type Store struct {
	dir    string
	limits Limits

	mu   sync.Mutex
	used int64
}

// OpenStore opens (creating) a store directory.
func OpenStore(dir string, l Limits) (*Store, error) {
	for _, d := range []string{"objects", "gens", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	s := &Store{dir: dir, limits: l}
	_ = os.RemoveAll(filepath.Join(dir, "tmp"))
	_ = os.MkdirAll(filepath.Join(dir, "tmp"), 0o700)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if i, err := d.Info(); err == nil {
				s.used += i.Size()
			}
		}
		return nil
	})
	return s, nil
}

// Used is the size of everything stored.
func (s *Store) Used() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used
}

func (s *Store) add(n int64) {
	s.mu.Lock()
	s.used += n
	s.mu.Unlock()
}

func (s *Store) objPath(sha string) string {
	return filepath.Join(s.dir, "objects", sha[:2], sha)
}

// Has reports whether content is stored.
func (s *Store) Has(sha string) bool {
	if len(sha) < 3 {
		return false
	}
	_, err := os.Stat(s.objPath(sha))
	return err == nil
}

// ErrQuota means the space's quota is used up.
var ErrQuota = errors.New("guard storage quota exceeded")

// Put copies a file into the store, hashing it on the way. It returns the
// SHA-256 and the number of bytes copied.
func (s *Store) Put(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	tmp, err := os.CreateTemp(filepath.Join(s.dir, "tmp"), "put-*")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), f)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	dst := s.objPath(sha)
	if _, err := os.Stat(dst); err == nil {
		return sha, n, nil // already stored
	}
	if s.Used()+n > s.limits.Quota {
		return "", n, ErrQuota
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", 0, err
	}
	s.add(n)
	return sha, n, nil
}

// Open returns stored content.
func (s *Store) Open(sha string) (*os.File, error) {
	if len(sha) < 3 {
		return nil, os.ErrNotExist
	}
	return os.Open(s.objPath(sha))
}

func newGenID(t time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return t.UTC().Format("20060102T150405.000") + "-" + hex.EncodeToString(b)
}

// Record writes a generation with its full manifest and the entries that
// changed in it.
func (s *Store) Record(g Generation, m manifest.Manifest, changed []manifest.Entry) (Generation, error) {
	if g.ID == "" {
		g.ID = newGenID(g.Time)
	}
	g.Files, g.Bytes = m.Files(), m.Bytes()
	g.Unprotected = 0
	for _, e := range m {
		if e.IsFile() && e.SHA256 == "" {
			g.Unprotected++
		}
	}
	base := filepath.Join(s.dir, "gens", g.ID)
	if err := s.writeGz(base+".m.gz", m.Sorted()); err != nil {
		return g, err
	}
	if err := s.writeGz(base+".d.gz", changed); err != nil {
		return g, err
	}
	b, _ := json.Marshal(g)
	if err := s.writeFile(base+".json", b); err != nil {
		return g, err
	}
	return g, nil
}

func (s *Store) writeFile(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if old, err := os.Stat(p); err == nil {
		s.add(-old.Size())
	}
	s.add(int64(len(b)))
	return os.Rename(tmp, p)
}

func (s *Store) writeGz(p string, v any) error {
	var buf strings.Builder
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(v); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return s.writeFile(p, []byte(buf.String()))
}

func readGz(p string) ([]manifest.Entry, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var out []manifest.Entry
	return out, json.NewDecoder(zr).Decode(&out)
}

// Generations lists all generations, oldest first.
func (s *Store) Generations() []Generation {
	files, _ := filepath.Glob(filepath.Join(s.dir, "gens", "*.json"))
	out := make([]Generation, 0, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var g Generation
		if json.Unmarshal(b, &g) == nil && g.ID != "" {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Manifest loads a generation's full manifest.
func (s *Store) Manifest(id string) (manifest.Manifest, error) {
	if strings.ContainsAny(id, `/\`) || id == "" {
		return nil, os.ErrNotExist
	}
	es, err := readGz(filepath.Join(s.dir, "gens", id+".m.gz"))
	if err != nil {
		return nil, err
	}
	m := manifest.Manifest{}
	for _, e := range es {
		m[e.Path] = e
	}
	return m, nil
}

// Changed loads the entries added or modified in a generation.
func (s *Store) Changed(id string) ([]manifest.Entry, error) {
	return readGz(filepath.Join(s.dir, "gens", id+".d.gz"))
}

// Delete removes a generation (its content objects are collected by GC).
func (s *Store) Delete(id string) {
	for _, ext := range []string{".json", ".m.gz", ".d.gz"} {
		p := filepath.Join(s.dir, "gens", id+ext)
		if st, err := os.Stat(p); err == nil {
			if os.Remove(p) == nil {
				s.add(-st.Size())
			}
		}
	}
}

// Prune drops generations according to the limits and then removes content
// no remaining generation refers to. keep is never removed (the current
// state, the generation a hold would restore). When the store is over its
// quota, the oldest unlabeled generations are dropped until it fits again.
func (s *Store) Prune(now time.Time, keep ...string) {
	gens := s.Generations()
	var autos []Generation
	for _, g := range gens {
		if contains(keep, g.ID) {
			continue
		}
		age := now.Sub(g.Time)
		if g.Checkpoint() {
			if age > s.limits.KeepLabeled {
				s.Delete(g.ID)
			}
			continue
		}
		if age > s.limits.KeepAuto {
			s.Delete(g.ID)
			continue
		}
		autos = append(autos, g)
	}
	// too many generations: drop the oldest unlabeled ones
	total := len(s.Generations())
	for len(autos) > 0 && total > s.limits.MaxGenerations {
		s.Delete(autos[0].ID)
		autos = autos[1:]
		total--
	}
	s.GC()
	for len(autos) > 0 && s.Used() > s.limits.Quota {
		s.Delete(autos[0].ID)
		autos = autos[1:]
		s.GC()
	}
}

// GC removes content objects that no generation refers to.
func (s *Store) GC() {
	ref := map[string]bool{}
	for _, g := range s.Generations() {
		m, err := s.Manifest(g.ID)
		if err != nil {
			return // never delete content when a manifest cannot be read
		}
		for _, e := range m {
			if e.SHA256 != "" {
				ref[e.SHA256] = true
			}
		}
	}
	_ = filepath.WalkDir(filepath.Join(s.dir, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || ref[d.Name()] {
			return nil
		}
		if st, err := d.Info(); err == nil && os.Remove(p) == nil {
			s.add(-st.Size())
		}
		return nil
	})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
