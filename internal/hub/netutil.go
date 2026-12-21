package hub

import (
	"github.com/Bizenits/FerryNest/internal/i18n"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ipCache struct {
	mu       sync.Mutex
	lastHost string
	ip       net.IP
	resolved time.Time
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return strings.Trim(h, "[]")
}

// publicHost is the host name clients should use for discovery/relay/STUN.
// Unless configured, it is the host the client used to reach this API –
// which makes the hub work with zero configuration.
func (s *Server) publicHost(r *http.Request) string {
	if s.Cfg.PublicHost != "" {
		return s.Cfg.PublicHost
	}
	if r != nil {
		if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
			return hostOnly(fh)
		}
		return hostOnly(r.Host)
	}
	s.publicIPs.mu.Lock()
	defer s.publicIPs.mu.Unlock()
	return s.publicIPs.lastHost
}

func (s *Server) rememberHost(r *http.Request) {
	h := s.publicHost(r)
	if h == "" {
		return
	}
	s.publicIPs.mu.Lock()
	s.publicIPs.lastHost = h
	s.publicIPs.mu.Unlock()
}

// PublicIP is used by STUN for the CHANGED-ADDRESS attribute.
func (s *Server) PublicIP() net.IP {
	if v := os.Getenv("FERRYNEST_PUBLIC_IP"); v != "" {
		return net.ParseIP(v)
	}
	c := &s.publicIPs
	c.mu.Lock()
	host := s.Cfg.PublicHost
	if host == "" {
		host = c.lastHost
	}
	if c.ip != nil && time.Since(c.resolved) < 10*time.Minute {
		ip := c.ip
		c.mu.Unlock()
		return ip
	}
	c.mu.Unlock()
	if host == "" {
		return nil
	}
	var ip net.IP
	if ip = net.ParseIP(host); ip == nil {
		if ips, err := net.LookupIP(host); err == nil && len(ips) > 0 {
			ip = ips[0]
			for _, x := range ips {
				if x.To4() != nil {
					ip = x
					break
				}
			}
		}
	}
	c.mu.Lock()
	c.ip, c.resolved = ip, time.Now()
	c.mu.Unlock()
	return ip
}

// ---- client downloads ----

var downloadPatterns = map[string][]string{
	"mac":     {"*.dmg", "*mac*.zip", "*darwin*.zip"},
	"windows": {"*setup*.exe", "*.exe", "*windows*.zip"},
	"linux":   {"*.AppImage", "*linux*.tar.gz", "*.deb"},
}

func (s *Server) findDownload(osName string) string {
	if s.Cfg.DownloadsDir == "" {
		return ""
	}
	for _, pat := range downloadPatterns[osName] {
		m, _ := filepath.Glob(filepath.Join(s.Cfg.DownloadsDir, pat))
		sort.Sort(sort.Reverse(sort.StringSlice(m))) // newest version name first
		if len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

func (s *Server) hDownloads(w http.ResponseWriter, r *http.Request) (any, error) {
	out := map[string]any{}
	for _, osName := range []string{"mac", "windows", "linux"} {
		if f := s.findDownload(osName); f != "" {
			st, _ := os.Stat(f)
			var size int64
			if st != nil {
				size = st.Size()
			}
			out[osName] = map[string]any{"file": filepath.Base(f), "size": size, "url": "/download/" + osName}
		} else if s.Cfg.DownloadBase != "" {
			out[osName] = map[string]any{"url": s.Cfg.DownloadBase}
		}
	}
	return out, nil
}

func (s *Server) hDownload(w http.ResponseWriter, r *http.Request) {
	f := s.findDownload(r.PathValue("os"))
	if f == "" {
		if s.Cfg.DownloadBase != "" {
			http.Redirect(w, r, s.Cfg.DownloadBase, http.StatusFound)
			return
		}
		http.Error(w, i18n.T(i18n.FromAcceptLanguage(r.Header.Get("Accept-Language")), "此服务器尚未放置该系统的客户端安装包（管理员可将安装包放入 data/downloads 目录）"), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(f)+`"`)
	http.ServeFile(w, r, f)
}
