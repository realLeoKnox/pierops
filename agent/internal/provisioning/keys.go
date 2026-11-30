package provisioning

import (
	"errors"

	"github.com/komari-monitor/komari-agent/internal/configkey"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// LoadVerifier requires a separately protected file and an out-of-band full
// configuration KeyID. Never derive expectedID from Enrollment or a response.
// There is no TOFU, key generation, automatic rotation or runtime activation.
func LoadVerifier(dir, name, expectedID string) (*Verifier, error) {
	if expectedID == "" {
		return nil, errors.New("configuration trust pin required")
	}
	key, err := configkey.Public(dir, name)
	if err != nil {
		return nil, err
	}
	if v2.ConfigSigningKeyID(key) != expectedID {
		return nil, errors.New("configuration verification key pin mismatch")
	}
	return NewVerifier(key)
}
