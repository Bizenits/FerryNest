package hub

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/devkey"
	"github.com/Bizenits/FerryNest/internal/ratelimit"
)

// Account and device protection: password rules, limits on guessing, the
// one-time code of the first setup, what a password change signs out, and
// the proof that a computer owns the device ID it signs in with.

// MinPassword is the shortest password accepted for new passwords.
// Existing shorter passwords keep working until they are changed.
const MinPassword = 10

// guardState is the in-memory part of the protections.
type guardState struct {
	once   sync.Once
	login  ratelimit.Limiter // per address and account
	addr   ratelimit.Limiter // per address, any account
	setup  ratelimit.Limiter
	mu     sync.Mutex
	secret []byte               // signs proof challenges
	used   map[string]time.Time // challenges already used
	dummy  []byte               // hash compared for unknown users
}

func (s *Server) guards() *guardState {
	g := &s.guard
	g.once.Do(func() {
		g.addr.Free = 30 // several people can share one address
		g.setup.PerMinute = 20
		g.secret = make([]byte, 32)
		_, _ = rand.Read(g.secret)
		g.used = map[string]time.Time{}
		g.dummy, _ = bcrypt.GenerateFromPassword(g.secret[:16], bcrypt.DefaultCost)
	})
	return g
}

// ---- who is asking ----

// trustedProxies are the addresses whose X-Forwarded-For header counts, on
// top of this machine itself (FERRYNEST_TRUSTED_PROXIES, addresses or
// ranges separated by commas).
var trustedProxies = sync.OnceValue(func() []*net.IPNet {
	var out []*net.IPNet
	for _, x := range strings.Split(os.Getenv("FERRYNEST_TRUSTED_PROXIES"), ",") {
		x = strings.TrimSpace(x)
		if ip := net.ParseIP(x); ip != nil {
			bits := 128
			if ip.To4() != nil {
				ip, bits = ip.To4(), 32
			}
			out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
		} else if _, n, err := net.ParseCIDR(x); err == nil {
			out = append(out, n)
		}
	}
	return out
})

func isProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	for _, n := range trustedProxies() {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP is the address a request comes from. Behind a reverse proxy it
// is the last X-Forwarded-For entry that is not a proxy itself; anything
// further left could be made up by the client.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !isProxy(net.ParseIP(host)) {
		return host
	}
	list := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(list) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(list[i]))
		if ip == nil {
			break
		}
		host = ip.String()
		if !isProxy(ip) {
			break
		}
	}
	return host
}

// ---- passwords ----

func validPassword(pw string) error {
	if len([]rune(pw)) < MinPassword {
		return httpErr(400, "密码至少 10 位")
	}
	if len(pw) > 72 { // bcrypt ignores the rest
		return httpErr(400, "密码最长 72 个字节")
	}
	return nil
}

var errTooMany = httpErr(429, "尝试次数太多，请稍后再试")

// checkPassword compares a password under the guessing limits. Unknown
// users take as long as known ones.
func (s *Server) checkPassword(r *http.Request, username, hash, password string) error {
	g, now := s.guards(), time.Now()
	ip := clientIP(r)
	key := ip + "\x00" + strings.ToLower(username)
	for _, l := range []struct {
		l *ratelimit.Limiter
		k string
	}{{&g.login, key}, {&g.addr, ip}} {
		if ok, _ := l.l.Allow(l.k, now); !ok {
			return errTooMany
		}
	}
	h := []byte(hash)
	if !strings.HasPrefix(hash, "$2") { // unknown user or account without a password
		h = g.dummy
	}
	if bcrypt.CompareHashAndPassword(h, []byte(password)) != nil || !strings.HasPrefix(hash, "$2") {
		g.login.Failed(key, now)
		g.addr.Failed(ip, now)
		return errWrongPassword
	}
	g.login.OK(key)
	return nil
}

var errWrongPassword = errors.New("wrong password")

// dropSessions signs a user out everywhere except on connected computers
// (they have their own keys and are removed one by one): web sessions
// other than keep, and links and codes that would still let a new computer
// join. Caller holds the write lock.
func dropSessions(d *data, userID, keep string) {
	toks := d.Tokens[:0]
	for _, t := range d.Tokens {
		if t.UserID != userID || t.DeviceID != "" || t.Hash == keep {
			toks = append(toks, t)
		}
	}
	d.Tokens = toks
	codes := d.JoinCodes[:0]
	for _, c := range d.JoinCodes {
		if c.UserID != userID {
			codes = append(codes, c)
		}
	}
	d.JoinCodes = codes
	pairs := d.PairCodes[:0]
	for _, c := range d.PairCodes {
		if c.UserID != userID || c.UsedBy != "" {
			pairs = append(pairs, c)
		}
	}
	d.PairCodes = pairs
	links := d.AgentLinks[:0]
	for _, l := range d.AgentLinks {
		if l.UserID != userID {
			links = append(links, l)
		}
	}
	d.AgentLinks = links
}

// requestToken returns the hash of the token a request signed in with.
func requestToken(r *http.Request) string {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		if c, err := r.Cookie("os_session"); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		return ""
	}
	return hashToken(tok)
}

// ---- first setup ----

const setupCodeFile = "setup-code"

// EnsureSetupCode returns the one-time code that creates the first
// account, so that nobody who finds a new server on the internet can take
// it over before its owner does. The code is kept in the data folder until
// the account exists. FERRYNEST_SETUP_CODE sets it for scripted installs.
func EnsureSetupCode(st *Store, dir string) (string, error) {
	path := filepath.Join(dir, setupCodeFile)
	if !st.NeedsSetup() {
		_ = os.Remove(path)
		return "", nil
	}
	if v := normCode(os.Getenv("FERRYNEST_SETUP_CODE")); v != "" {
		if len(v) < 8 {
			return "", errors.New("FERRYNEST_SETUP_CODE must have at least 8 letters and digits")
		}
		return v, nil
	}
	if b, err := os.ReadFile(path); err == nil {
		if c := normCode(string(b)); len(c) >= 8 {
			return c, nil
		}
	}
	c := RandomCode(12)
	if err := os.WriteFile(path, []byte(FormatSetupCode(c)+"\n"), 0o600); err != nil {
		return "", err
	}
	return c, nil
}

// FormatSetupCode groups a code for reading: ABCD-EFGH-JKLM.
func FormatSetupCode(c string) string {
	var b strings.Builder
	for i, r := range c {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normCode(c string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return -1
	}, c)
}

// checkSetup allows the first setup only with the setup code. The hub
// inside a desktop app is set up by that app, never over the network.
func (s *Server) checkSetup(r *http.Request, code string) error {
	if s.Cfg.LAN {
		return httpErr(403, "这台主机由它自己的 FerryNest 应用管理，请用配对码加入")
	}
	if s.Cfg.SetupCode == "" {
		return nil
	}
	g, now, ip := s.guards(), time.Now(), clientIP(r)
	if ok, _ := g.setup.Allow(ip, now); !ok {
		return errTooMany
	}
	if subtle.ConstantTimeCompare([]byte(normCode(code)), []byte(s.Cfg.SetupCode)) != 1 {
		g.setup.Failed(ip, now)
		return httpErr(403, "初始化码不对。它显示在服务器的启动日志里，也保存在数据文件夹的 setup-code 文件中")
	}
	return nil
}

// setupDone removes the used code.
func (s *Server) setupDone() {
	_ = os.Remove(filepath.Join(filepath.Dir(s.Store.path), setupCodeFile))
}

// ---- proof of the device ID ----

// DeviceProof shows that a computer owns the device ID it signs in with: a
// signature over a challenge of this hub, made with the certificate the ID
// is derived from.
type DeviceProof struct {
	Challenge string `json:"challenge"`
	Cert      string `json:"cert"`
	Sig       string `json:"sig"`
}

const challengeTTL = 5 * time.Minute

// ProofMessage is what a computer signs.
func ProofMessage(hubID, challenge, deviceID string) []byte {
	return devkey.Message("device-proof/1", hubID, challenge, deviceID)
}

// hChallenge hands out a challenge. It is not stored: it carries its time
// and a MAC, and only challenges that were used are remembered.
func (s *Server) hChallenge(w http.ResponseWriter, r *http.Request) (any, error) {
	b := make([]byte, 24, 56)
	binary.BigEndian.PutUint64(b, uint64(time.Now().Unix()))
	_, _ = rand.Read(b[8:])
	return map[string]string{"challenge": base64.RawURLEncoding.EncodeToString(append(b, s.challengeMAC(b)...))}, nil
}

func (s *Server) challengeMAC(b []byte) []byte {
	m := hmac.New(sha256.New, s.guards().secret)
	m.Write(b)
	return m.Sum(nil)
}

func (s *Server) useChallenge(c string) bool {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(b) != 56 || !hmac.Equal(b[24:], s.challengeMAC(b[:24])) {
		return false
	}
	now := time.Now()
	age := now.Sub(time.Unix(int64(binary.BigEndian.Uint64(b)), 0))
	if age < -time.Minute || age > challengeTTL {
		return false
	}
	g := s.guards()
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, t := range g.used {
		if now.Sub(t) > 2*challengeTTL {
			delete(g.used, k)
		}
	}
	if _, seen := g.used[c]; seen {
		return false
	}
	g.used[c] = now
	return true
}

// checkProof verifies the proof in info and sets info.proven. A missing
// proof is accepted here (clients before 1.4); a wrong one never is.
func (s *Server) checkProof(info *DeviceInfo) error {
	if info == nil {
		return nil
	}
	info.proven = false
	p := info.Proof
	if p == nil {
		return nil
	}
	id := devid.Normalize(info.DeviceID)
	if id == "" {
		return httpErr(400, "无效的设备标识")
	}
	if devkey.Verify(id, p.Cert, ProofMessage(s.HubID.String(), p.Challenge, id), p.Sig) != nil || !s.useChallenge(p.Challenge) {
		return httpErr(400, "无法确认这台电脑的身份，请重试")
	}
	info.proven = true
	return nil
}

// takeOver decides whether a sign-in may move a device ID away from the
// account that has it now.
func takeOver(info *DeviceInfo) error {
	if info.proven {
		return nil
	}
	return httpErr(409, "这台电脑已经登录了另一个账号。请把 FerryNest 更新到最新版本再试，或先在原来的账号里移除它")
}
