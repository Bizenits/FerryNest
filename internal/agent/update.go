package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Notice about new versions. Once a day the client reads the number of the
// latest release from GitHub. The request carries nothing about this
// computer or its files; it can be switched off in the settings or with
// FERRYNEST_NO_UPDATE_CHECK=1. Nothing is downloaded or installed.

const (
	releasesAPI = "https://api.github.com/repos/Bizenits/FerryNest/releases/latest"
	releasePage = "https://github.com/Bizenits/FerryNest/releases/latest"
)

func (a *Agent) updateCheckOn() bool {
	return (a.cfg.UpdateCheck == nil || *a.cfg.UpdateCheck) && os.Getenv("FERRYNEST_NO_UPDATE_CHECK") == ""
}

func (a *Agent) updateLoop(ctx context.Context) {
	if _, ok := parseVersion(a.Version); !ok {
		return // a development build
	}
	wait := time.Minute // not while everything is starting
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 24 * time.Hour
		a.mu.Lock()
		on := a.updateCheckOn()
		a.mu.Unlock()
		if !on {
			wait = time.Hour
			continue
		}
		v, err := latestVersion(ctx, releasesAPI)
		if err != nil {
			wait = 6 * time.Hour
			continue
		}
		a.mu.Lock()
		fresh := newerVersion(v, a.Version) && a.latestVersion != v
		a.latestVersion = v
		a.mu.Unlock()
		if fresh {
			a.notify(a.T("FerryNest 有新版本"), a.Tf("可以更新到 %s，在设置里查看。", v))
		}
	}
}

func latestVersion(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "FerryNest")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var r struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return "", err
	}
	v := strings.TrimPrefix(r.Tag, "v")
	if _, ok := parseVersion(v); !ok {
		return "", fmt.Errorf("unexpected version %q", r.Tag)
	}
	return v, nil
}

// parseVersion reads "1.4.0"; anything else, such as "1.4.0-rc.1", is not a
// release.
func parseVersion(s string) (v [3]int, ok bool) {
	p := strings.Split(s, ".")
	if len(p) != 3 {
		return v, false
	}
	for i := range p {
		n, err := strconv.Atoi(p[i])
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func newerVersion(a, b string) bool {
	x, ok1 := parseVersion(a)
	y, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}
