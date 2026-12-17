package v2

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// ManagedInspection reports one owned interface, never keys or arbitrary command output.
type ManagedInspection struct {
	Interface         string          `json:"interface"`
	ObservedAt        time.Time       `json:"observed_at"`
	CommittedRevision int64           `json:"committed_revision"`
	Fingerprint       string          `json:"fingerprint"`
	Peers             []InspectedPeer `json:"peers"`
	Forwarding        *bool           `json:"forwarding"`
	ForwardPolicy     string          `json:"forward_policy"`
}
type InspectedPeer struct {
	Fingerprint string   `json:"fingerprint"`
	AllowedIPs  []string `json:"allowed_ips"`
}

func WireGuardFingerprint(key string) string {
	raw, err := base64.StdEncoding.Strict().DecodeString(key)
	if err != nil || len(raw) != 32 || len(key) != 44 || [32]byte(raw) == [32]byte{} {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
