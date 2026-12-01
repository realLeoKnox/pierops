package provisioning

import (
	"crypto/ed25519"
	"errors"
	"io"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// Verifier snapshots a separately provisioned configuration trust key. It must
// never be initialized from the envelope or an untrusted enrollment response.
type Verifier struct {
	pinned ed25519.PublicKey
	trust  verifierTrust
}

func NewVerifier(pinned ed25519.PublicKey) (*Verifier, error) {
	if len(pinned) != ed25519.PublicKeySize {
		return nil, errors.New("invalid pinned configuration key")
	}
	return &Verifier{pinned: append(ed25519.PublicKey{}, pinned...)}, nil
}

// VerifyAndPlan authenticates exact bytes then previews local constraints. It
// does not persist a revision, authorize operations, or apply configuration.
func (v *Verifier) VerifyAndPlan(r io.Reader, node string, revision uint64, local, supported []string, now time.Time) (Preview, error) {
	if v == nil {
		return Preview{}, errors.New("configuration trust unavailable")
	}
	e, err := v2.DecodeSignedConfig(r)
	if err != nil {
		return Preview{}, err
	}
	p, err := v.verify(e, node, revision, now, false)
	if err != nil {
		return Preview{}, err
	}
	preview, err := Plan(node, revision, p, local, supported, now)
	if err != nil {
		return Preview{}, err
	}
	preview.Mode = "verified_preview_only"
	preview.SignatureVerified = true
	return preview, nil
}
