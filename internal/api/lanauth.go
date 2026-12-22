package api

import (
	"crypto/subtle"
	"errors"
	"html"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// UIPasswordFile is the bcrypt hash of the web UI password, in the config
// directory. It exists only where the UI is opened from other computers
// (a NAS); on a desktop the UI is local and needs no password.
const UIPasswordFile = "ui-password"

// SetUIPassword stores a new web UI password.
func SetUIPassword(path, password string) error {
	if len([]rune(password)) < 8 {
		return errors.New("password must have at least 8 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, h, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loginLimiter slows down password guessing: a few tries per address, then
// a pause that doubles with every further failure; plus a global cap.
type loginLimiter struct {
	mu     sync.Mutex
	fails  map[string]int
	until  map[string]time.Time
	recent []time.Time
}

func (l *loginLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.until[ip]) {
		return false
	}
	keep := l.recent[:0]
	for _, t := range l.recent {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	l.recent = keep
	return len(l.recent) < 30
}

func (l *loginLimiter) failed(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recent = append(l.recent, now)
	l.fails[ip]++
	if n := l.fails[ip]; n >= 5 {
		d := time.Duration(1<<min(n-5, 10)) * 30 * time.Second
		l.until[ip] = now.Add(d)
	}
}

func (l *loginLimiter) ok(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, ip)
	delete(l.until, ip)
}

// ProtectLAN guards a web UI that other computers open (e.g. on a NAS):
// the password from passwordFile logs in and sets the session cookie; the
// start-up link with ?token= keeps working.
func ProtectLAN(h http.Handler, token, passwordFile string) http.Handler {
	lim := &loginLimiter{fails: map[string]int{}, until: map[string]time.Time{}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setCookie := func() {
			http.SetCookie(w, &http.Cookie{Name: "ferrynest", Value: token, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600})
		}
		if t := r.URL.Query().Get("token"); t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			setCookie()
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if c, err := r.Cookie("ferrynest"); err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(token)) == 1 {
			h.ServeHTTP(w, r)
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		msg := ""
		if r.Method == http.MethodPost && r.URL.Path == "/login" {
			now := time.Now()
			if !lim.allow(ip, now) {
				msg = "尝试次数太多，请稍后再试 · Too many attempts, try again later"
			} else {
				hash, err := os.ReadFile(passwordFile)
				pw := r.FormValue("password")
				if err == nil && bcrypt.CompareHashAndPassword([]byte(strings.TrimSpace(string(hash))), []byte(pw)) == nil {
					lim.ok(ip)
					setCookie()
					http.Redirect(w, r, "/", http.StatusFound)
					return
				}
				lim.failed(ip, now)
				msg = "密码不对 · Wrong password"
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>FerryNest</title>
<style>body{font-family:-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;background:#f4f6fa;display:flex;justify-content:center;padding-top:15vh;margin:0}
form{background:#fff;padding:32px;border-radius:14px;box-shadow:0 4px 24px #0001;width:300px}h1{font-size:20px;margin:0 0 6px}p{color:#667;font-size:13px;margin:0 0 18px}
input,button{width:100%;box-sizing:border-box;padding:10px;border-radius:8px;font-size:15px}input{border:1px solid #ccd}button{margin-top:12px;border:0;background:#2563eb;color:#fff;cursor:pointer}.e{color:#c22;font-size:13px;margin-top:10px}</style>
<form method="post" action="/login"><h1>FerryNest</h1><p>输入安装时设置的管理密码 · Enter the password set at installation</p>
<input type="password" name="password" autofocus autocomplete="current-password"><button>登录 · Sign in</button>` +
			func() string {
				if msg == "" {
					return ""
				}
				return `<div class="e">` + html.EscapeString(msg) + `</div>`
			}() + `</form>`))
	})
}
