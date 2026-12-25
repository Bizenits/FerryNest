// Package hubclient talks to an FerryNest Hub.
package hubclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/pake"
)

type Client struct {
	Base  string
	Token string
	Lang  string // preferred language for messages from the hub
	Pin   string // hub ID the TLS certificate must have (LAN hosts with self-signed certificates)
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

// NewPinned is New for a hub whose TLS certificate is identified by its hub
// ID instead of a certificate authority (the LAN host mode). An empty pin
// behaves like New.
func NewPinned(base, token, pin string) *Client {
	c := New(base, token)
	if pin != "" {
		c.Pin = pin
		c.HTTP.Transport = pinnedTransport(pin)
	}
	return c
}

// ErrPinMismatch means the server is not the hub we paired with.
var ErrPinMismatch = errors.New("hub identity mismatch")

func pinnedTransport(pin string) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true, // verified below against the pinned hub ID
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || devid.FromCert(raw[0]).String() != pin {
				return ErrPinMismatch
			}
			return nil
		},
	}
	return t
}

// PeekHubID connects to a TLS hub without trusting it and returns the hub
// ID of its certificate. It is only used together with pairing, which
// binds that ID into the code exchange so an impostor fails.
func PeekHubID(ctx context.Context, base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" {
		return "", errors.New("not a TLS hub")
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	d := &tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return "", err
	}
	defer c.Close()
	cs := c.(*tls.Conn).ConnectionState()
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("no certificate")
	}
	return devid.FromCert(cs.PeerCertificates[0].Raw).String(), nil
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
		if errors.Is(err, ErrPinMismatch) {
			return errors.New(i18n.T(c.lang(), "服务器身份与配对时不一致，已拒绝连接"))
		}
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
	LAN          bool   `json:"lan"`
	Product      string `json:"product"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	NeedsSetup   bool   `json:"needsSetup"`
	Registration string `json:"registration"`
	HubID        string `json:"hubId"`
	SetupCode    bool   `json:"setupCode"`
}

func (c *Client) Info(ctx context.Context) (*HubInfo, error) {
	var i HubInfo
	if err := c.Do(ctx, "GET", "/hub/info", nil, &i); err != nil {
		return nil, err
	}
	if i.Product != "ferrynest-hub" && i.Product != "foldferry-hub" && i.Product != "opensync-hub" {
		return nil, errors.New(i18n.T(c.lang(), "这个地址不是 FerryNest 服务器"))
	}
	return &i, nil
}

// Challenge asks for a challenge to prove the device ID with; "" when the
// hub is older and does not know this.
func (c *Client) Challenge(ctx context.Context) string {
	var r struct {
		Challenge string `json:"challenge"`
	}
	if c.Do(ctx, "GET", "/auth/challenge", nil, &r) != nil {
		return ""
	}
	return r.Challenge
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

func (c *Client) Setup(ctx context.Context, user, pass, code string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	var r hub.LoginResponse
	return &r, c.Do(ctx, "POST", "/setup", map[string]any{"username": user, "password": pass, "code": code, "device": dev}, &r)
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

// Pair signs a new computer in with a pairing code shown on a computer that
// is already connected. hubID must be the identity the connection was
// verified against (the pin, or the hub's reported ID for CA-signed hubs);
// it is bound into the exchange so an impostor server cannot complete it.
func (c *Client) Pair(ctx context.Context, code, hubID string, dev hub.DeviceInfo) (*hub.LoginResponse, error) {
	code = hub.NormalizePairCode(code)
	if len(code) != 6 {
		return nil, errors.New(i18n.T(c.lang(), "配对码是 6 位数字"))
	}
	st, msg, err := pake.Start(pake.Client, code, "pair")
	if err != nil {
		return nil, err
	}
	var start struct {
		Session    string `json:"session"`
		HubID      string `json:"hubId"`
		Candidates []struct {
			Msg     string `json:"msg"`
			Confirm string `json:"confirm"`
		} `json:"candidates"`
	}
	if err := c.Do(ctx, "POST", "/pair/start", map[string]any{"msg": base64.StdEncoding.EncodeToString(msg), "device": dev}, &start); err != nil {
		return nil, err
	}
	devID := devid.Normalize(dev.DeviceID)
	for i, cand := range start.Candidates {
		peer, err1 := base64.StdEncoding.DecodeString(cand.Msg)
		confirm, err2 := base64.StdEncoding.DecodeString(cand.Confirm)
		if err1 != nil || err2 != nil {
			continue
		}
		keys, err := st.Finish(peer, devID, hubID)
		if err != nil || !pake.Equal(keys.ServerConfirm, confirm) {
			continue
		}
		// The server proved it knows the code: now prove it back.
		var r hub.LoginResponse
		err = c.Do(ctx, "POST", "/pair/finish", map[string]any{"session": start.Session, "index": i,
			"confirm": base64.StdEncoding.EncodeToString(keys.ClientConfirm)}, &r)
		return &r, err
	}
	return nil, &APIError{Status: 400, Msg: i18n.T(c.lang(), "配对码错误或已过期，请在已连接的电脑上重新获取")}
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
	Pin  string // hub ID from an "id" parameter (LAN host links)
	Key  string // key of an agent link, after "#": never sent to the hub
}

// ParseLink understands:
//
//	https://hub.example.com/j/ABCD2345   device join link
//	https://hub.example.com/i/ABCD2345   account invite link
//	ferrynest://join?link=<one of the above>
//	hub.example.com:8080                 plain server address
func ParseLink(s string) (*Link, error) {
	s = strings.TrimSpace(s)
	if IsAppLink(s) {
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
	pin := devid.Normalize(u.Query().Get("id"))
	key := ""
	if f, err := url.ParseQuery(u.Fragment); err == nil {
		key = f.Get("k")
	}
	u.RawQuery, u.Fragment = "", ""
	full := strings.TrimRight(u.String(), "/")
	if m := linkRe.FindStringSubmatch(full); m != nil {
		kind := "join"
		if strings.EqualFold(m[2], "i") {
			kind = "invite"
		}
		return &Link{Hub: m[1], Kind: kind, Code: strings.ToUpper(m[3]), Pin: pin, Key: key}, nil
	}
	return &Link{Hub: u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), Pin: pin}, nil
}

// IsAppLink matches ferrynest:// links and the pre-rename foldferry:// and
// opensync:// ones.
func IsAppLink(s string) bool {
	l := strings.ToLower(s)
	for _, p := range []string{"ferrynest://", "foldferry://", "opensync://"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// LooksLikeLink reports whether clipboard text is worth offering.
func LooksLikeLink(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) > 300 || strings.ContainsAny(s, " \n\t") {
		return false
	}
	if IsAppLink(s) {
		return true
	}
	l, err := ParseLink(s)
	return err == nil && l.Kind != ""
}
