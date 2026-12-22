// Package legacy reads an existing (stand-alone) Syncthing installation so
// its folders can be migrated into FerryNest, and pauses those folders in
// the old installation so two engines never work on the same files.
package legacy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

type Folder struct {
	ID      string
	Label   string
	Path    string
	Type    string
	Paused  bool
	Devices []string // device IDs, excluding this installation itself
}

type Device struct {
	ID   string
	Name string
}

type Config struct {
	Dir        string
	MyID       string
	Folders    []Folder
	Devices    []Device
	GUIAddress string
	GUITLS     bool
	APIKey     string
}

// DeviceName returns the configured name of a device id.
func (c *Config) DeviceName(id string) string {
	for _, d := range c.Devices {
		if d.ID == id {
			if d.Name != "" {
				return d.Name
			}
			break
		}
	}
	if len(id) >= 7 {
		return id[:7]
	}
	return id
}

// Candidates lists directories where a Syncthing config may live.
func Candidates() []string {
	if v := os.Getenv("FERRYNEST_LEGACY_SYNCTHING"); v != "" {
		return []string{v}
	}
	home, _ := os.UserHomeDir()
	var c []string
	switch runtime.GOOS {
	case "darwin":
		c = append(c, filepath.Join(home, "Library", "Application Support", "Syncthing"))
	case "windows":
		if l := os.Getenv("LOCALAPPDATA"); l != "" {
			c = append(c, filepath.Join(l, "Syncthing"))
		}
	default:
		if s := os.Getenv("XDG_STATE_HOME"); s != "" {
			c = append(c, filepath.Join(s, "syncthing"))
		}
		c = append(c, filepath.Join(home, ".local", "state", "syncthing"))
		if s := os.Getenv("XDG_CONFIG_HOME"); s != "" {
			c = append(c, filepath.Join(s, "syncthing"))
		}
		c = append(c, filepath.Join(home, ".config", "syncthing"))
		c = append(c, nasCandidates()...)
	}
	return c
}

// nasRoot is "/" except in tests.
var nasRoot = "/"

// nasCandidates: Syncthing installed from a NAS app center. fnOS (飞牛)
// keeps the Syncthing app's data in /vol<N>/@appdata/syncthing.
func nasCandidates() []string {
	var c []string
	for _, pat := range []string{"vol*/@appdata/syncthing", "vol*/@appdata/syncthing/config", "var/apps/syncthing/var"} {
		m, _ := filepath.Glob(filepath.Join(nasRoot, pat))
		c = append(c, m...)
	}
	return c
}

// Find returns the first Syncthing configuration found, skipping exclude
// (FerryNest's own private engine directory).
func Find(exclude string) (*Config, error) {
	for _, dir := range Candidates() {
		if exclude != "" && filepath.Clean(dir) == filepath.Clean(exclude) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "config.xml")); err == nil {
			return Load(dir)
		}
	}
	return nil, os.ErrNotExist
}

type xmlConfig struct {
	Folders []struct {
		ID      string `xml:"id,attr"`
		Label   string `xml:"label,attr"`
		Path    string `xml:"path,attr"`
		Type    string `xml:"type,attr"`
		Paused  bool   `xml:"paused"`
		Devices []struct {
			ID string `xml:"id,attr"`
		} `xml:"device"`
	} `xml:"folder"`
	Devices []struct {
		ID   string `xml:"id,attr"`
		Name string `xml:"name,attr"`
	} `xml:"device"`
	GUI struct {
		TLS     bool   `xml:"tls,attr"`
		Address string `xml:"address"`
		APIKey  string `xml:"apikey"`
	} `xml:"gui"`
}

// Load parses <dir>/config.xml.
func Load(dir string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(dir, "config.xml"))
	if err != nil {
		return nil, err
	}
	var x xmlConfig
	if err := xml.Unmarshal(b, &x); err != nil {
		return nil, fmt.Errorf("config.xml: %w", err)
	}
	c := &Config{Dir: dir, GUIAddress: x.GUI.Address, GUITLS: x.GUI.TLS, APIKey: x.GUI.APIKey}
	if pb, err := os.ReadFile(filepath.Join(dir, "cert.pem")); err == nil {
		if blk, _ := pem.Decode(pb); blk != nil {
			c.MyID = devid.FromCert(blk.Bytes).String()
		}
	}
	for _, d := range x.Devices {
		c.Devices = append(c.Devices, Device{ID: d.ID, Name: d.Name})
	}
	home, _ := os.UserHomeDir()
	for _, f := range x.Folders {
		if f.ID == "" {
			continue
		}
		p := f.Path
		if strings.HasPrefix(p, "~") {
			p = filepath.Join(home, p[1:])
		}
		fo := Folder{ID: f.ID, Label: f.Label, Path: filepath.Clean(p), Type: f.Type, Paused: f.Paused}
		if fo.Label == "" {
			fo.Label = filepath.Base(fo.Path)
		}
		for _, d := range f.Devices {
			if d.ID != c.MyID {
				fo.Devices = append(fo.Devices, d.ID)
			}
		}
		c.Folders = append(c.Folders, fo)
	}
	return c, nil
}

func (c *Config) baseURL() string {
	addr := c.GUIAddress
	if addr == "" {
		addr = "127.0.0.1:8384"
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	if strings.HasPrefix(addr, "[::]:") || strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1:" + addr[strings.LastIndex(addr, ":")+1:]
	}
	scheme := "http"
	if c.GUITLS {
		scheme = "https"
	}
	return scheme + "://" + addr
}

var client = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
	TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // local self-signed GUI certificate
}}

// Running reports whether THIS Syncthing installation is running: something
// must answer on its GUI address with its API key and its device ID (another
// instance could be using the same port).
func (c *Config) Running(ctx context.Context) bool {
	req, _ := http.NewRequestWithContext(ctx, "GET", c.baseURL()+"/rest/system/status", nil)
	req.Header.Set("X-API-Key", c.APIKey)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var st struct {
		MyID string `json:"myID"`
	}
	if json.NewDecoder(resp.Body).Decode(&st) != nil {
		return false
	}
	return c.MyID == "" || st.MyID == c.MyID
}

// SetPaused pauses/resumes a folder. When the old Syncthing is running this
// uses its REST API; otherwise config.xml is edited (a backup is kept).
func (c *Config) SetPaused(ctx context.Context, id string, paused bool) error {
	if c.Running(ctx) {
		body := fmt.Sprintf(`{"paused":%v}`, paused)
		req, _ := http.NewRequestWithContext(ctx, "PATCH", c.baseURL()+"/rest/config/folders/"+url.PathEscape(id), strings.NewReader(body))
		req.Header.Set("X-API-Key", c.APIKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("syncthing: HTTP %d", resp.StatusCode)
		}
		return nil
	}
	return c.editPaused(id, paused)
}

func (c *Config) editPaused(id string, paused bool) error {
	p := filepath.Join(c.Dir, "config.xml")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	re := regexp.MustCompile(`(?s)<folder id="` + regexp.QuoteMeta(id) + `".*?</folder>`)
	loc := re.FindIndex(b)
	if loc == nil {
		return errors.New("folder not found in config.xml")
	}
	block := b[loc[0]:loc[1]]
	want := []byte(fmt.Sprintf("<paused>%v</paused>", paused))
	pr := regexp.MustCompile(`<paused>(true|false)</paused>`)
	var nb []byte
	if pr.Match(block) {
		nb = pr.ReplaceAll(block, want)
	} else {
		nb = bytes.Replace(block, []byte("</folder>"), append(append([]byte(nil), want...), []byte("</folder>")...), 1)
	}
	if bytes.Equal(nb, block) {
		return nil
	}
	if _, err := os.Stat(p + ".ferrynest-backup"); os.IsNotExist(err) {
		if err := os.WriteFile(p+".ferrynest-backup", b, 0o600); err != nil {
			return err
		}
	}
	out := append(append(append([]byte(nil), b[:loc[0]]...), nb...), b[loc[1]:]...)
	return os.WriteFile(p, out, 0o600)
}
