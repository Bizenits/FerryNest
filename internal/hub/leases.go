package hub

import (
	"net/http"
	"strings"
	"time"
)

// Write leases let the agents of several computers take turns on one
// space: while a device holds the lease, every other computer syncs the
// space "receive only" (see agent.effectiveFolderType), so only the holder's
// edits go out. A lease is advisory to the hub and enforced by the clients.

// Lease is the current write lease of a space (at most one).
type Lease struct {
	DeviceID   string    `json:"deviceId"` // hub device row id of the holder
	DeviceName string    `json:"deviceName"`
	Holder     string    `json:"holder"` // free label, e.g. "claude-code@ci"
	Reason     string    `json:"reason,omitempty"`
	AcquiredAt time.Time `json:"acquiredAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// Active reports whether the lease is still in force at now.
func (l *Lease) Active(now time.Time) bool { return l != nil && now.Before(l.ExpiresAt) }

const (
	leaseMax     = 2 * time.Hour
	leaseDefault = 30 * time.Minute
)

type leaseReq struct {
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason"`
	Holder  string `json:"holder"`
}

func leaseDuration(min int) (time.Duration, error) {
	if min == 0 {
		return leaseDefault, nil
	}
	d := time.Duration(min) * time.Minute
	if min < 0 || d > leaseMax {
		return 0, httpErr(400, "租约时长需在 1 到 120 分钟之间")
	}
	return d, nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// leaseSpace resolves the space for a lease call by its holder device.
func (s *Server) leaseSpace(d *data, a *ctxAuth, id string) (*Space, *Device, error) {
	if a.device == nil {
		return nil, nil, httpErr(400, "只有设备可以持有租约")
	}
	sp := s.ownSpace(d, a, id)
	if sp == nil {
		return nil, nil, httpErr(404, "空间不存在")
	}
	dv := d.device(a.device.ID)
	m := sp.member(a.device.ID)
	if dv == nil || m == nil || m.Status != MemberJoined {
		return nil, nil, httpErr(400, "本机没有同步这个空间")
	}
	if m.Mode == ModeReceiveOnly {
		return nil, nil, httpErr(400, "本机对这个空间是“仅下载”，不能持有写入租约")
	}
	return sp, dv, nil
}

func heldByOther(sp *Space, devID string, now time.Time) error {
	if sp.Lease.Active(now) && sp.Lease.DeviceID != devID {
		return httpErr(409, "另一台设备正持有这个空间的写入租约")
	}
	return nil
}

// hAcquireLease takes the lease, or renews it when this device holds it.
func (s *Server) hAcquireLease(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req leaseReq
	if r.ContentLength != 0 {
		if err := readJSON(r, &req); err != nil {
			return nil, err
		}
	}
	dur, err := leaseDuration(req.Minutes)
	if err != nil {
		return nil, err
	}
	var out *Lease
	err = s.Store.Write(func(d *data) ([]string, error) {
		sp, dv, err := s.leaseSpace(d, a, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if err := heldByOther(sp, dv.ID, now); err != nil {
			return nil, err
		}
		l := &Lease{DeviceID: dv.ID, DeviceName: dv.Name, Holder: clip(req.Holder, 60), Reason: clip(req.Reason, 200),
			AcquiredAt: now, ExpiresAt: now.Add(dur)}
		if sp.Lease.Active(now) { // renewal keeps the start
			l.AcquiredAt = sp.Lease.AcquiredAt
			if l.Holder == "" {
				l.Holder = sp.Lease.Holder
			}
			if l.Reason == "" {
				l.Reason = sp.Lease.Reason
			}
		}
		if dv.Agent != nil && dv.Agent.ExpiresAt.Before(l.ExpiresAt) {
			l.ExpiresAt = dv.Agent.ExpiresAt
		}
		sp.Lease, out = l, l
		sp.UpdatedAt = now
		return []string{sp.UserID}, nil
	})
	return out, err
}

// hRenewLease extends a lease this device holds.
func (s *Server) hRenewLease(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req leaseReq
	_ = readJSON(r, &req)
	dur, err := leaseDuration(req.Minutes)
	if err != nil {
		return nil, err
	}
	var out *Lease
	err = s.Store.Write(func(d *data) ([]string, error) {
		sp, dv, err := s.leaseSpace(d, a, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if !sp.Lease.Active(now) || sp.Lease.DeviceID != dv.ID {
			if err := heldByOther(sp, dv.ID, now); err != nil {
				return nil, err
			}
			return nil, httpErr(409, "本机没有持有这个空间的租约")
		}
		cp := *sp.Lease
		cp.ExpiresAt = now.Add(dur)
		if dv.Agent != nil && dv.Agent.ExpiresAt.Before(cp.ExpiresAt) {
			cp.ExpiresAt = dv.Agent.ExpiresAt
		}
		sp.Lease, out = &cp, &cp
		sp.UpdatedAt = now
		return []string{sp.UserID}, nil
	})
	return out, err
}

// hReleaseLease gives up a lease held by this device (no-op otherwise free).
func (s *Server) hReleaseLease(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		if a.device == nil {
			return nil, httpErr(400, "只有设备可以持有租约")
		}
		sp := s.ownSpace(d, a, r.PathValue("id"))
		if sp == nil {
			return nil, httpErr(404, "空间不存在")
		}
		now := time.Now()
		if !sp.Lease.Active(now) {
			sp.Lease = nil
			return nil, nil
		}
		if sp.Lease.DeviceID != a.device.ID {
			return nil, heldByOther(sp, a.device.ID, now)
		}
		sp.Lease = nil
		sp.UpdatedAt = now
		return []string{sp.UserID}, nil
	})
	return map[string]bool{"ok": true}, err
}

// hBreakLease removes someone else's lease: the space owner (web session or
// any of their full devices) or a hub admin. Agent devices cannot.
func (s *Server) hBreakLease(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		sp := d.space(r.PathValue("id"))
		if sp == nil || (sp.UserID != a.user.ID && !a.user.IsAdmin) {
			return nil, httpErr(404, "空间不存在")
		}
		if sp.Lease == nil {
			return nil, nil
		}
		sp.Lease = nil
		sp.UpdatedAt = time.Now()
		return []string{sp.UserID}, nil
	})
	return map[string]bool{"ok": true}, err
}
