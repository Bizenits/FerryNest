// Package hubclient talks to an FoldFerry Hub.
package hubclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/opensync/opensync/internal/hub"
	"github.com/opensync/opensync/internal/i18n"
)

type Client struct {
	Base  string
	Token string
	Lang  string // preferred language for messages from the hub
	HTTP  *http.Client
}

func (c *Client) lang() string {
	if c.Lang != "" {
		return c.Lang
	}
	return i18n.App()
}

func New(base, token string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 75 * time.Second}}
}

// APIError is an error returned by the hub with a user facing message.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return e.Msg }

func IsUnauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api/v1"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Lang != "" {
		req.Header.Set("Accept-Language", c.Lang)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return errors.New(i18n.Tf(c.lang(), "无法连接服务器：%v", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&e)
		if e.Error == "" {
			e.Error = i18n.Tf(c.lang(), "服务器返回错误 %d", resp.StatusCode)
		}
		return &APIError{resp.StatusCode, e.Error}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type HubInfo struct {
	Product      string `json:"product"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	NeedsSetup   bool   `json:"needsSetup"`
	Registration string `json:"registration"`
	HubID        string `json:"hubId"`
}

func (c *Client) Info(ctx context.Context) (*HubInfo, error) {
	var i HubInfo
	if err := c.Do(ctx, "GET", "/hub/info", nil, &i); err != nil {
		return nil, err
	}
	if i.Product != "foldferry-hub" && i.Product != "opensync-hub" {
		return nil, errors.New(i18n.T(c.lang(), "这个地址不是 FoldFerry 服务器"))
	}
	return &i, nil
}

func (c *Client) Join(ctx context.Context, code string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	var r hub.LoginResponse
	return &r, c.Do(ctx, "POST", "/join", map[string]any{"code": code, "device": dev}, &r)
}

func (c *Client) Login(ctx context.Context, user, pass string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	var r hub.LoginResponse
	return &r, c.Do(ctx, "POST", "/auth/login", map[string]any{"username": user, "password": pass, "device": dev}, &r)
}

func (c *Client) Register(ctx context.Context, user, pass, invite string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	var r hub.LoginResponse
	return &r, c.Do(ctx, "POST", "/auth/register", map[string]any{"username": user, "password": pass, "invite": invite, "device": dev}, &r)
}

func (c *Client) Setup(ctx context.Context, user, pass string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	var r hub.LoginResponse
	return &r, c.Do(ctx, "POST", "/setup", map[string]any{"username": user, "password": pass, "device": dev}, &r)
}

func (c *Client) State(ctx context.Context, rev uint64, wait time.Duration) (*hub.StateView, error) {
	var s hub.StateView
	return &s, c.Do(ctx, "GET", fmt.Sprintf("/state?rev=%d&wait=%d", rev, int(wait.Seconds())), nil, &s)
}

func (c *Client) Heartbeat(ctx context.Context, st hub.DeviceStatus, platform, version string) ([]hub.DeviceView, error) {
	var r struct {
		Devices []hub.DeviceView `json:"devices"`
	}
	return r.Devices, c.Do(ctx, "POST", "/heartbeat", map[string]any{"status": st, "platform": platform, "version": version}, &r)
}

func (c *Client) NewLink(ctx context.Context) (map[string]any, error) {
	var r map[string]any
	return r, c.Do(ctx, "POST", "/links", map[string]any{}, &r)
}

// ---- link parsing ----

var linkRe = regexp.MustCompile(`(?i)^(.*?)/(j|i)/([A-Z0-9]{6,12})/?$`)

// Link is a parsed connection link.
type Link struct {
	Hub  string // base URL
	Kind string // "join", "invite" or "" (plain server address)
	Code string
}

// ParseLink understands:
//
//	https://hub.example.com/j/ABCD2345   device join link
//	https://hub.example.com/i/ABCD2345   account invite link
//	foldferry://join?link=<one of the above>
//	hub.example.com:8080                 plain server address
func ParseLink(s string) (*Link, error) {
	s = strings.TrimSpace(s)
	if isAppLink(s) {
		u, err := url.Parse(s)
		if err != nil {
			return nil, errors.New(i18n.T(i18n.App(), "无法识别的链接"))
		}
		if l := u.Query().Get("link"); l != "" {
			s = l
		} else if h := u.Query().Get("hub"); h != "" {
			s = h
			if c := u.Query().Get("code"); c != "" {
				s = strings.TrimRight(h, "/") + "/j/" + c
			}
		}
	}
	if s == "" {
		return nil, errors.New(i18n.T(i18n.App(), "请输入连接链接或服务器地址"))
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New(i18n.T(i18n.App(), "无法识别的链接，请检查是否复制完整"))
	}
	u.RawQuery, u.Fragment = "", ""
	full := strings.TrimRight(u.String(), "/")
	if m := linkRe.FindStringSubmatch(full); m != nil {
		kind := "join"
		if strings.EqualFold(m[2], "i") {
			kind = "invite"
		}
		return &Link{Hub: m[1], Kind: kind, Code: strings.ToUpper(m[3])}, nil
	}
	return &Link{Hub: u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/")}, nil
}

// isAppLink matches foldferry:// links and the pre-rename opensync:// ones.
func isAppLink(s string) bool {
	l := strings.ToLower(s)
	return strings.HasPrefix(l, "foldferry://") || strings.HasPrefix(l, "opensync://")
}

// LooksLikeLink reports whether clipboard text is worth offering.
func LooksLikeLink(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) > 300 || strings.ContainsAny(s, " \n\t") {
		return false
	}
	if isAppLink(s) {
		return true
	}
	l, err := ParseLink(s)
	return err == nil && l.Kind != ""
}
