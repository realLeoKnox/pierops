package mtlstransport

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
)

func parseCertificates(raw []byte) ([]*x509.Certificate, error) {
	var certificates []*x509.Certificate
	for len(strings.TrimSpace(string(raw))) > 0 {
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("invalid ClientAuth root bundle")
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("invalid ClientAuth root certificate")
		}
		certificates = append(certificates, certificate)
		raw = rest
	}
	if len(certificates) == 0 {
		return nil, errors.New("empty ClientAuth root bundle")
	}
	return certificates, nil
}
