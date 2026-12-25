package hub

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/pake"
)

// PairCode is a short numeric code shown on a computer that is already
// connected. A new computer types it to join the same account. The code
// itself never travels over the network (SPAKE2), so a wrong "host" picked
// by mistake learns nothing and cannot pair in the user's name.
type PairCode struct {
	Code      string    `json:"code"`
	UserID    string    `json:"userId"`
	CreatedBy string    `json:"createdBy,omitempty"` // device row id
	Failures  int       `json:"failures"`
	UsedBy    string    `json:"usedBy,omitempty"` // name of the paired device
	UsedByID  string    `json:"usedById,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedAt time.Time `json:"createdAt"`
}

const (
	pairCodeTTL      = 10 * time.Minute
	pairMaxFailures  = 5
	pairMaxActive    = 20
	pairSessionTTL   = time.Minute
	pakeContext      = "pair"
	pairStartPerMin  = 30
	pairCodeDigits   = 6
	pairCodeMaxValue = 1000000
)

func (c *PairCode) active(now time.Time) bool {
	return c.UsedBy == "" && now.Before(c.ExpiresAt) && c.Failures < pairMaxFailures
}

type pairCandidate struct {
	code string
	keys *pake.Keys
}

type pairSession struct {
	device     DeviceInfo
	candidates []pairCandidate
	created    time.Time
}

type pairState struct {
	mu       sync.Mutex
	sessions map[string]*pairSession
	starts   []time.Time
}

var pairs = struct {
	sync.Mutex
	m map[*Server]*pairState
}{m: map[*Server]*pairState{}}

func (s *Server) pairState() *pairState {
	pairs.Lock()
	defer pairs.Unlock()
	p := pairs.m[s]
	if p == nil {
		p = &pairState{sessions: map[string]*pairSession{}}
		pairs.m[s] = p
	}
	return p
}

func randomDigits() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(pairCodeMaxValue))
	return fmt.Sprintf("%0*d", pairCodeDigits, n.Int64())
}

// NormalizePairCode strips spaces and dashes users may type.
func NormalizePairCode(c string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, c)
}

// hNewPairCode issues a pairing code for the caller's account.
func (s *Server) hNewPairCode(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	now := time.Now()
	pc := &PairCode{UserID: a.user.ID, ExpiresAt: now.Add(pairCodeTTL), CreatedAt: now}
	if a.device != nil {
		pc.CreatedBy = a.device.ID
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		keep := d.PairCodes[:0]
		taken := map[string]bool{}
		for _, c := range d.PairCodes {
			if c.active(now) || (c.UsedBy != "" && now.Sub(c.CreatedAt) < time.Hour) {
				keep = append(keep, c)
				taken[c.Code] = true
			}
		}
		active := 0
		for _, c := range keep {
			if c.active(now) {
				active++
			}
		}
		if active >= pairMaxActive {
			return nil, httpErr(429, "配对码太多，请稍后再试")
		}
		for {
			pc.Code = randomDigits()
			if !taken[pc.Code] {
				break
			}
		}
		d.PairCodes = append(keep, pc)
		return nil, nil
	})
	return map[string]any{"code": pc.Code, "expiresAt": pc.ExpiresAt}, err
}

// hPairCodeStatus lets the computer showing a code see when it was used.
func (s *Server) hPairCodeStatus(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	code := NormalizePairCode(r.PathValue("code"))
	out := map[string]any{"status": "expired"}
	now := time.Now()
	s.Store.Read(func(d *data) {
		for _, c := range d.PairCodes {
			if c.Code != code || c.UserID != a.user.ID {
				continue
			}
			switch {
			case c.UsedBy != "":
				out = map[string]any{"status": "used", "deviceName": c.UsedBy, "deviceRowId": c.UsedByID}
			case c.active(now):
				out = map[string]any{"status": "waiting", "expiresAt": c.ExpiresAt, "failures": c.Failures}
			}
		}
	})
	return out, nil
}

// hPairStart runs the server half of SPAKE2 against every active code
// (usually exactly one). The client finds the candidate whose confirmation
// matches the code it typed; it learns nothing about the others.
func (s *Server) hPairStart(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Msg    string      `json:"msg"`
		Device *DeviceInfo `json:"device"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if req.Device == nil || devid.Normalize(req.Device.DeviceID) == "" {
		return nil, httpErr(400, "缺少设备信息")
	}
	if err := s.checkProof(req.Device); err != nil {
		return nil, err
	}
	clientMsg, err := base64.StdEncoding.DecodeString(req.Msg)
	if err != nil {
		return nil, httpErr(400, "请求格式错误")
	}
	ps := s.pairState()
	now := time.Now()
	ps.mu.Lock()
	recent := ps.starts[:0]
	for _, t := range ps.starts {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	ps.starts = recent
	if len(recent) >= pairStartPerMin {
		ps.mu.Unlock()
		return nil, httpErr(429, "尝试次数过多，请稍后再试")
	}
	ps.starts = append(ps.starts, now)
	for id, sess := range ps.sessions {
		if now.Sub(sess.created) > pairSessionTTL {
			delete(ps.sessions, id)
		}
	}
	ps.mu.Unlock()

	clientID := devid.Normalize(req.Device.DeviceID)
	hubID := s.HubID.String()
	var codes []string
	// Every start counts as an attempt against every active code; a code
	// that sees too many failed attempts stops working.
	_ = s.Store.Write(func(d *data) ([]string, error) {
		for _, c := range d.PairCodes {
			if c.active(now) {
				c.Failures++
				codes = append(codes, c.Code)
			}
		}
		return nil, nil
	})
	sess := &pairSession{device: *req.Device, created: now}
	type cand struct {
		Msg     string `json:"msg"`
		Confirm string `json:"confirm"`
	}
	out := []cand{}
	for _, code := range codes {
		st, msg, err := pake.Start(pake.Server, code, pakeContext)
		if err != nil {
			return nil, err
		}
		keys, err := st.Finish(clientMsg, clientID, hubID)
		if err != nil {
			return nil, httpErr(400, "请求格式错误")
		}
		sess.candidates = append(sess.candidates, pairCandidate{code: code, keys: keys})
		out = append(out, cand{Msg: base64.StdEncoding.EncodeToString(msg), Confirm: base64.StdEncoding.EncodeToString(keys.ServerConfirm)})
	}
	if len(out) == 0 {
		return nil, httpErr(400, "配对码错误或已过期，请在已连接的电脑上重新获取")
	}
	id := RandomString(24)
	ps.mu.Lock()
	ps.sessions[id] = sess
	ps.mu.Unlock()
	var hubName string
	s.Store.Read(func(d *data) { hubName = d.Settings.HubName })
	return map[string]any{"session": id, "hubId": hubID, "hubName": hubName, "candidates": out}, nil
}

// hPairFinish verifies the client's confirmation and signs the computer in.
func (s *Server) hPairFinish(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Session string `json:"session"`
		Index   int    `json:"index"`
		Confirm string `json:"confirm"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	ps := s.pairState()
	ps.mu.Lock()
	sess := ps.sessions[req.Session]
	delete(ps.sessions, req.Session)
	ps.mu.Unlock()
	if sess == nil || time.Since(sess.created) > pairSessionTTL || req.Index < 0 || req.Index >= len(sess.candidates) {
		return nil, httpErr(400, "配对已超时，请重试")
	}
	confirm, _ := base64.StdEncoding.DecodeString(req.Confirm)
	cand := sess.candidates[req.Index]
	if !pake.Equal(confirm, cand.keys.ClientConfirm) {
		return nil, httpErr(400, "配对码错误或已过期，请在已连接的电脑上重新获取")
	}
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		var pc *PairCode
		for _, c := range d.PairCodes {
			if c.Code == cand.code && c.UsedBy == "" && time.Now().Before(c.ExpiresAt) {
				pc = c
			}
		}
		if pc == nil {
			return nil, httpErr(400, "配对码错误或已过期，请在已连接的电脑上重新获取")
		}
		u := d.user(pc.UserID)
		if u == nil {
			return nil, httpErr(400, "账号不存在")
		}
		var err error
		res, err = s.loginResult(d, u, &sess.device)
		if err != nil {
			return nil, err
		}
		pc.UsedBy = res.Device.Name
		pc.UsedByID = res.Device.ID
		return []string{u.ID}, nil
	})
	return res, err
}
