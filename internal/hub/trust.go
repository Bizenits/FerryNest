package hub

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/devkey"
)

// Trust between computers. The hub relays who is part of an account, but it
// does not decide whom the computers sync with: a computer accepts a new
// one only after the user confirmed it on a computer that is already
// connected. That computer signs a statement (a vouch) with its device key;
// the others check the signature themselves. The hub only stores and
// relays these statements and cannot make them, because it has no device
// key. See internal/agent/trust.go for the rules the computers follow.

// Vouch says "device By confirms device X for this account".
type Vouch struct {
	By string `json:"by"` // device ID of the signer
	At int64  `json:"at"` // unix milliseconds
	// Agent devices: the only folders the confirmation covers, and its end.
	Folders []string `json:"folders,omitempty"`
	Until   int64    `json:"until,omitempty"`
	Sig     string   `json:"sig"`
}

// AgentGrant confirms in advance every computer that joins with one agent
// device link. The link carries a private key the hub never gets to see;
// Key is its public half, and a computer joining with the link signs its
// device ID with it (Device.LinkSig).
type AgentGrant struct {
	Vouch
	Key string `json:"key"` // ed25519 public key, base64
}

// PeerList is what a new computer accepted from the hub when it joined, so
// that the user's other computers can notice a computer they do not know.
type PeerList struct {
	Peers []string `json:"peers"`
	At    int64    `json:"at"`
	Sig   string   `json:"sig"`
}

// TrustInfo is the trust part of a device, stored and relayed as is.
type TrustInfo struct {
	Cert    string      `json:"cert,omitempty"`
	Vouches []*Vouch    `json:"vouches,omitempty"`
	Peers   *PeerList   `json:"peers,omitempty"`
	Grant   *AgentGrant `json:"grant,omitempty"`
	LinkSig string      `json:"linkSig,omitempty"`
}

// VouchMessage is what the signer of a vouch signs.
func VouchMessage(hubID, device string, v *Vouch) []byte {
	return devkey.Message("vouch/1", append([]string{hubID, v.By, device, strconv.FormatInt(v.At, 10), strconv.FormatInt(v.Until, 10)}, v.Folders...)...)
}

// GrantMessage is what the creator of an agent link signs.
func GrantMessage(hubID string, g *AgentGrant) []byte {
	return devkey.Message("agent-grant/1", append([]string{hubID, g.By, g.Key, strconv.FormatInt(g.At, 10), strconv.FormatInt(g.Until, 10)}, g.Folders...)...)
}

// LinkJoinMessage is what a computer signs with the key from an agent link.
func LinkJoinMessage(hubID, device string) []byte {
	return devkey.Message("agent-join/1", hubID, device)
}

// PeersMessage is what a new computer signs for its PeerList.
func PeersMessage(hubID, device string, p *PeerList) []byte {
	return devkey.Message("peers/1", append([]string{hubID, device, strconv.FormatInt(p.At, 10)}, p.Peers...)...)
}

// VerifyLinkSig checks a LinkSig against the public key of a grant.
func VerifyLinkSig(hubID, device, key, sig string) bool {
	k, err1 := base64.StdEncoding.DecodeString(key)
	s, err2 := base64.StdEncoding.DecodeString(sig)
	return err1 == nil && err2 == nil && len(k) == ed25519.PublicKeySize && ed25519.Verify(k, LinkJoinMessage(hubID, device), s)
}

const maxVouches = 64 // per device

// awaitsConfirm reports whether dv is new and a computer that was in the
// account before has to confirm it. Computers with older clients do not ask.
func (d *data) awaitsConfirm(dv *Device) bool {
	if !dv.Unconfirmed {
		return false
	}
	for _, x := range d.Devices {
		if x != dv && x.UserID == dv.UserID && x.Agent == nil && x.Confirms && !x.CreatedAt.After(dv.CreatedAt) {
			return true
		}
	}
	return false
}

// hTrust stores the certificate, peer list and vouches of the calling
// computer. Everything is checked here too, so that a computer cannot fill
// the account with junk; the receiving computers check again.
func (s *Server) hTrust(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	if a.device == nil {
		return nil, httpErr(400, "只有电脑可以确认其它电脑")
	}
	var req struct {
		Cert    string    `json:"cert"`
		Peers   *PeerList `json:"peers"`
		Vouches []struct {
			Device string `json:"device"` // device ID
			Vouch
		} `json:"vouches"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	me, hubID := a.device.DeviceID, s.HubID.String()
	bad := httpErr(400, "签名无效")
	if devkey.CertID(req.Cert) != me || len(req.Vouches) > 1000 {
		return nil, bad
	}
	if p := req.Peers; p != nil && (len(p.Peers) > 1000 || devkey.Verify(me, req.Cert, PeersMessage(hubID, me, p), p.Sig) != nil) {
		return nil, bad
	}
	for i := range req.Vouches {
		v := &req.Vouches[i]
		v.Device = devid.Normalize(v.Device)
		if a.device.Agent != nil || v.By != me || v.Device == me || len(v.Folders) > 1000 ||
			devkey.Verify(me, req.Cert, VouchMessage(hubID, v.Device, &v.Vouch), v.Sig) != nil {
			return nil, bad
		}
	}
	changed := false
	err := s.Store.Write(func(d *data) ([]string, error) {
		dv := d.device(a.device.ID)
		if dv == nil {
			return nil, httpErr(401, "设备已被移除")
		}
		if dv.Trust.Cert != req.Cert || !dv.Confirms {
			dv.Trust.Cert, dv.Confirms, changed = req.Cert, true, true
		}
		if p := req.Peers; p != nil && (dv.Trust.Peers == nil || dv.Trust.Peers.Sig != p.Sig) {
			dv.Trust.Peers, changed = p, true
		}
		for i := range req.Vouches {
			v := req.Vouches[i].Vouch
			t := d.deviceBySTID(req.Vouches[i].Device)
			if t == nil || t.UserID != dv.UserID {
				continue // removed meanwhile
			}
			t.Trust.Vouches = slices.DeleteFunc(append([]*Vouch(nil), t.Trust.Vouches...), func(x *Vouch) bool { return x.By == me })
			if len(t.Trust.Vouches) >= maxVouches {
				t.Trust.Vouches = t.Trust.Vouches[1:]
			}
			t.Trust.Vouches = append(t.Trust.Vouches, &v)
			t.Unconfirmed = false
			changed = true
		}
		if !changed {
			return nil, nil
		}
		return []string{dv.UserID}, nil
	})
	return map[string]bool{"ok": true}, err
}

// checkGrant validates the grant a computer sends with a new agent link.
func (s *Server) checkGrant(g *AgentGrant, a *ctxAuth, cert string) error {
	if g == nil {
		return nil
	}
	if a.device == nil || g.By != a.device.DeviceID || len(g.Folders) == 0 || g.Until <= time.Now().UnixMilli() ||
		devkey.Verify(g.By, cert, GrantMessage(s.HubID.String(), g), g.Sig) != nil {
		return httpErr(400, "签名无效")
	}
	return nil
}
