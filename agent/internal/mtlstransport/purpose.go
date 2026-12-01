package mtlstransport

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"

	"github.com/komari-monitor/komari-agent/internal/enrollment"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// ConfigurationPurposeKeys reads the actual immutable enrolled identity,
// ticket key, ClientAuth chain/roots and separately protected ServerAuth roots.
// It returns public keys only. No network response supplies configuration trust.
func ConfigurationPurposeKeys(identity, serverCA string) ([]ed25519.PublicKey, string, error) {
	invalid := errors.New("configuration purpose inventory unavailable")
	metadata, pair, roots, err := enrollment.LoadIdentity(identity)
	if err != nil || serverCA == "" {
		return nil, "", invalid
	}
	ticket, err := v2.ParsePublicKey(metadata.HubPublicKey)
	if err != nil {
		return nil, "", invalid
	}
	keys := []ed25519.PublicKey{ticket}
	add := func(der []byte) error {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return invalid
		}
		if pub, ok := cert.PublicKey.(ed25519.PublicKey); ok {
			keys = append(keys, pub)
		}
		return nil
	}
	for _, der := range pair.Certificate {
		if add(der) != nil {
			return nil, "", invalid
		}
	}
	server, err := readServerCA(serverCA)
	if err != nil {
		return nil, "", invalid
	}
	for _, raw := range [][]byte{roots, server} {
		count := 0
		for len(raw) > 0 {
			block, rest := pem.Decode(raw)
			if block == nil || block.Type != "CERTIFICATE" || add(block.Bytes) != nil {
				return nil, "", invalid
			}
			raw = rest
			count++
		}
		if count == 0 {
			return nil, "", invalid
		}
	}
	return keys, metadata.NodeUUID, nil
}
