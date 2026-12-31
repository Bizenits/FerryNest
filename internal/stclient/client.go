// Package stclient is a small client for the Syncthing REST API.
package stclient

import (
	"bytes"
	"context"
	"encoding/json"
	"expvar"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Client struct {
	Base   string // http://127.0.0.1:port
	APIKey string
	HTTP   *http.Client
}

func New(base, apiKey string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), APIKey: apiKey, HTTP: &http.Client{Timeout: 70 * time.Second}}
}

type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("syncthing: %d %s", e.Status, strings.TrimSpace(e.Body))
}

// calls counts engine API requests by path, for diagnostics (/debug/vars
// when FERRYNEST_DEV_PPROF is set).
var calls = expvar.NewMap("engine_calls")

var configWrites atomic.Uint64

// ConfigWrites counts configuration changes made through any client, so
// callers can cache what they read from /rest/config.
func ConfigWrites() uint64 { return configWrites.Load() }

func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	calls.Add(method+" "+p, 1)
	if method != "GET" && strings.HasPrefix(p, "/rest/config") {
		configWrites.Add(1)
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.APIKey)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &Error{resp.StatusCode, string(b)}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Obj is a loosely typed config object; we only touch the fields we manage
// and keep everything else Syncthing put there.
type Obj = map[string]any

func (c *Client) Health(ctx context.Context) error {
	return c.Do(ctx, "GET", "/rest/noauth/health", nil, nil)
}

type SystemStatus struct {
	MyID      string `json:"myID"`
	StartTime string `json:"startTime"`
	Uptime    int64  `json:"uptime"`
}

func (c *Client) Status(ctx context.Context) (SystemStatus, error) {
	var s SystemStatus
	return s, c.Do(ctx, "GET", "/rest/system/status", nil, &s)
}

func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	return v.Version, c.Do(ctx, "GET", "/rest/system/version", nil, &v)
}

func (c *Client) Shutdown(ctx context.Context) error {
	return c.Do(ctx, "POST", "/rest/system/shutdown", nil, nil)
}

// ---- config ----

func (c *Client) Options(ctx context.Context) (Obj, error) {
	var o Obj
	return o, c.Do(ctx, "GET", "/rest/config/options", nil, &o)
}

func (c *Client) PatchOptions(ctx context.Context, o Obj) error {
	return c.Do(ctx, "PATCH", "/rest/config/options", o, nil)
}

func (c *Client) PatchGUI(ctx context.Context, o Obj) error {
	return c.Do(ctx, "PATCH", "/rest/config/gui", o, nil)
}

// GUI is the login of the engine's own web page; Password is a bcrypt hash.
type GUI struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (c *Client) GUI(ctx context.Context) (GUI, error) {
	var g GUI
	return g, c.Do(ctx, "GET", "/rest/config/gui", nil, &g)
}

func (c *Client) Devices(ctx context.Context) ([]Obj, error) {
	var o []Obj
	return o, c.Do(ctx, "GET", "/rest/config/devices", nil, &o)
}

func (c *Client) DefaultDevice(ctx context.Context) (Obj, error) {
	var o Obj
	return o, c.Do(ctx, "GET", "/rest/config/defaults/device", nil, &o)
}

func (c *Client) PutDevice(ctx context.Context, d Obj) error {
	return c.Do(ctx, "PUT", "/rest/config/devices/"+url.PathEscape(fmt.Sprint(d["deviceID"])), d, nil)
}

func (c *Client) DeleteDevice(ctx context.Context, id string) error {
	return c.Do(ctx, "DELETE", "/rest/config/devices/"+url.PathEscape(id), nil, nil)
}

func (c *Client) Folders(ctx context.Context) ([]Obj, error) {
	var o []Obj
	return o, c.Do(ctx, "GET", "/rest/config/folders", nil, &o)
}

func (c *Client) DefaultFolder(ctx context.Context) (Obj, error) {
	var o Obj
	return o, c.Do(ctx, "GET", "/rest/config/defaults/folder", nil, &o)
}

func (c *Client) PutFolder(ctx context.Context, f Obj) error {
	return c.Do(ctx, "PUT", "/rest/config/folders/"+url.PathEscape(fmt.Sprint(f["id"])), f, nil)
}

func (c *Client) DeleteFolder(ctx context.Context, id string) error {
	return c.Do(ctx, "DELETE", "/rest/config/folders/"+url.PathEscape(id), nil, nil)
}

// ---- database / runtime ----

type FolderStatus struct {
	GlobalBytes             int64  `json:"globalBytes"`
	GlobalFiles             int64  `json:"globalFiles"`
	GlobalDeleted           int64  `json:"globalDeleted"`
	LocalBytes              int64  `json:"localBytes"`
	LocalFiles              int64  `json:"localFiles"`
	InSyncBytes             int64  `json:"inSyncBytes"`
	InSyncFiles             int64  `json:"inSyncFiles"`
	NeedBytes               int64  `json:"needBytes"`
	NeedFiles               int64  `json:"needFiles"`
	NeedDeletes             int64  `json:"needDeletes"`
	PullErrors              int    `json:"pullErrors"`
	Errors                  int    `json:"errors"`
	State                   string `json:"state"`
	StateChanged            string `json:"stateChanged"`
	Error                   string `json:"error"`
	ReceiveOnlyChangedFiles int64  `json:"receiveOnlyChangedFiles"`
}

func (c *Client) FolderStatus(ctx context.Context, folder string) (FolderStatus, error) {
	var s FolderStatus
	return s, c.Do(ctx, "GET", "/rest/db/status?folder="+url.QueryEscape(folder), nil, &s)
}

type Completion struct {
	Completion  float64 `json:"completion"`
	GlobalBytes int64   `json:"globalBytes"`
	NeedBytes   int64   `json:"needBytes"`
	NeedItems   int64   `json:"needItems"`
	RemoteState string  `json:"remoteState"`
}

func (c *Client) Completion(ctx context.Context, folder, device string) (Completion, error) {
	var s Completion
	return s, c.Do(ctx, "GET", "/rest/db/completion?folder="+url.QueryEscape(folder)+"&device="+url.QueryEscape(device), nil, &s)
}

type Connection struct {
	Connected     bool   `json:"connected"`
	Paused        bool   `json:"paused"`
	Address       string `json:"address"`
	Type          string `json:"type"`
	IsLocal       bool   `json:"isLocal"`
	InBytesTotal  int64  `json:"inBytesTotal"`
	OutBytesTotal int64  `json:"outBytesTotal"`
	ClientVersion string `json:"clientVersion"`
}

type Connections struct {
	Connections map[string]Connection `json:"connections"`
	Total       Connection            `json:"total"`
}

func (c *Client) Connections(ctx context.Context) (Connections, error) {
	var s Connections
	return s, c.Do(ctx, "GET", "/rest/system/connections", nil, &s)
}

type Event struct {
	ID   int             `json:"id"`
	Type string          `json:"type"`
	Time time.Time       `json:"time"`
	Data json.RawMessage `json:"data"`
}

func (c *Client) Events(ctx context.Context, since int, timeout time.Duration, types string) ([]Event, error) {
	var ev []Event
	q := "/rest/events?since=" + strconv.Itoa(since) + "&timeout=" + strconv.Itoa(int(timeout.Seconds()))
	if types != "" {
		q += "&events=" + url.QueryEscape(types)
	}
	return ev, c.Do(ctx, "GET", q, nil, &ev)
}

type FileVersion struct {
	VersionTime time.Time `json:"versionTime"`
	ModTime     time.Time `json:"modTime"`
	Size        int64     `json:"size"`
}

func (c *Client) Versions(ctx context.Context, folder string) (map[string][]FileVersion, error) {
	var v map[string][]FileVersion
	return v, c.Do(ctx, "GET", "/rest/folder/versions?folder="+url.QueryEscape(folder), nil, &v)
}

func (c *Client) RestoreVersions(ctx context.Context, folder string, files map[string]time.Time) (map[string]string, error) {
	var out map[string]string
	return out, c.Do(ctx, "POST", "/rest/folder/versions?folder="+url.QueryEscape(folder), files, &out)
}

func (c *Client) Ignores(ctx context.Context, folder string) ([]string, error) {
	var v struct {
		Ignore []string `json:"ignore"`
	}
	return v.Ignore, c.Do(ctx, "GET", "/rest/db/ignores?folder="+url.QueryEscape(folder), nil, &v)
}

func (c *Client) SetIgnores(ctx context.Context, folder string, lines []string) error {
	if lines == nil {
		lines = []string{}
	}
	return c.Do(ctx, "POST", "/rest/db/ignores?folder="+url.QueryEscape(folder), map[string][]string{"ignore": lines}, nil)
}

func (c *Client) Scan(ctx context.Context, folder string) error {
	return c.Do(ctx, "POST", "/rest/db/scan?folder="+url.QueryEscape(folder), nil, nil)
}

type FolderError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

func (c *Client) FolderErrors(ctx context.Context, folder string) ([]FolderError, error) {
	var v struct {
		Errors []FolderError `json:"errors"`
	}
	return v.Errors, c.Do(ctx, "GET", "/rest/folder/errors?folder="+url.QueryEscape(folder), nil, &v)
}

// Revert undoes local changes in a receive-only folder.
func (c *Client) Revert(ctx context.Context, folder string) error {
	return c.Do(ctx, "POST", "/rest/db/revert?folder="+url.QueryEscape(folder), nil, nil)
}

// Override pushes the local state of a send-only folder to everyone.
func (c *Client) Override(ctx context.Context, folder string) error {
	return c.Do(ctx, "POST", "/rest/db/override?folder="+url.QueryEscape(folder), nil, nil)
}

// NetStatus is the part of /rest/system/status describing listeners and
// discovery.
type NetStatus struct {
	ConnectionServiceStatus map[string]struct {
		Error *string `json:"error"`
	} `json:"connectionServiceStatus"`
	DiscoveryErrors map[string]string `json:"discoveryErrors"`
}

func (c *Client) NetStatus(ctx context.Context) (NetStatus, error) {
	var s NetStatus
	return s, c.Do(ctx, "GET", "/rest/system/status", nil, &s)
}

// DiscoveryCache returns the addresses the engine learned for each device
// from discovery (device ID → addresses).
func (c *Client) DiscoveryCache(ctx context.Context) (map[string][]string, error) {
	var raw map[string]struct {
		Addresses []string `json:"addresses"`
	}
	if err := c.Do(ctx, "GET", "/rest/system/discovery", nil, &raw); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for k, v := range raw {
		out[k] = v.Addresses
	}
	return out, nil
}

// ScanSubs scans only the given paths of a folder (nil: the whole folder).
func (c *Client) ScanSubs(ctx context.Context, folder string, subs []string) error {
	q := "/rest/db/scan?folder=" + url.QueryEscape(folder)
	for _, s := range subs {
		q += "&sub=" + url.QueryEscape(s)
	}
	return c.Do(ctx, "POST", q, nil, nil)
}

// FileDeleted reports whether the engine's local index records path as
// deleted. Paths the index does not know report false.
func (c *Client) FileDeleted(ctx context.Context, folder, path string) (bool, error) {
	var v struct {
		Local struct {
			Deleted bool `json:"deleted"`
		} `json:"local"`
	}
	err := c.Do(ctx, "GET", "/rest/db/file?folder="+url.QueryEscape(folder)+"&file="+url.QueryEscape(path), nil, &v)
	if e, ok := err.(*Error); ok && e.Status == 404 {
		return false, nil
	}
	return v.Local.Deleted, err
}
