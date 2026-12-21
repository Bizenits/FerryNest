package hub

import "time"

// Content digests for verify_sync. A client computes the digest of a space
// only when the space is idle, so a heartbeat sent while it is busy (or
// right after a restart) carries none. The hub keeps the latest digest per
// device and space until a newer one arrives, so the other computers can
// still compare against it (DigestAt tells them how old it is).

// keepDigests returns status with digests missing from it filled in from
// the previous status of the same device. Values that do not look like a
// digest (64 lowercase hex characters) are dropped: the hub never relays
// anything else in these fields.
func keepDigests(prev, status DeviceStatus) DeviceStatus {
	for id, ss := range status.Spaces {
		if ss.Digest != "" && !isDigest(ss.Digest) {
			ss.Digest, ss.DigestAt, ss.DigestFiles = "", time.Time{}, 0
		}
		if ss.Digest == "" {
			if old, ok := prev.Spaces[id]; ok && isDigest(old.Digest) {
				ss.Digest, ss.DigestAt, ss.DigestFiles = old.Digest, old.DigestAt, old.DigestFiles
			}
		}
		status.Spaces[id] = ss
	}
	return status
}

func isDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
