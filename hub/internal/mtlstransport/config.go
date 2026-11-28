// Package mtlstransport configures the dedicated, end-to-end Agent TLS listener.
// It does not accept proxy identity headers or expose the Web administration app.
package mtlstransport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/pki"
)

type Config struct {
	Listen string
	TLS    *tls.Config
}

func FromEnv(service *machine.Service, pk *pki.Service) (*Config, error) {
	listen := strings.TrimSpace(os.Getenv("PIEROPS_MTLS_LISTEN"))
	cert := strings.TrimSpace(os.Getenv("PIEROPS_MTLS_SERVER_CERT"))
	key := strings.TrimSpace(os.Getenv("PIEROPS_MTLS_SERVER_KEY"))
	ca := strings.TrimSpace(os.Getenv("PIEROPS_MTLS_SERVER_CA"))
	if listen == "" && cert == "" && key == "" && ca == "" {
		return nil, nil
	}
	if listen == "" || cert == "" || key == "" {
		return nil, errors.New("PIEROPS_MTLS_LISTEN, PIEROPS_MTLS_SERVER_CERT and PIEROPS_MTLS_SERVER_KEY must be configured together")
	}
	pair, err := pki.ReadServerKeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	var roots *x509.CertPool
	if ca != "" {
		raw, err := pki.ReadTransportBundle(ca)
		if err != nil {
			return nil, err
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(raw) {
			return nil, errors.New("invalid separate ServerAuth CA bundle")
		}
	} else {
		roots, err = x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
	}
	config, err := NewTLSConfig(service, pk, pair, roots)
	if err != nil {
		return nil, err
	}
	return &Config{Listen: listen, TLS: config}, nil
}
func NewTLSConfig(service *machine.Service, pk *pki.Service, pair tls.Certificate, serverRoots *x509.CertPool) (*tls.Config, error) {
	if service == nil || pk == nil || !pk.Enabled() || !pk.Authority().Managed() {
		return nil, errors.New("dedicated mTLS requires managed PKI and machine authentication state")
	}
	if pair.Leaf == nil && len(pair.Certificate) > 0 {
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, err
		}
		pair.Leaf = leaf
	}
	if err := pk.Authority().ValidateServerAuthSeparation(pair, serverRoots, time.Now().UTC()); err != nil {
		return nil, err
	}
	verify := func(state tls.ConnectionState) error {
		if state.Version != tls.VersionTLS13 || state.DidResume || len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
			return machine.ErrDenied
		}
		var chain []byte
		for _, cert := range state.PeerCertificates {
			chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := service.Verify(ctx, chain, true, time.Now().UTC())
		return err
	}
	build := func() (*tls.Config, error) {
		authority, err := pk.Authority().Current(time.Now().UTC())
		if err != nil {
			return nil, err
		}
		config := authority.ServerClientTLSConfig(nil)
		config.VerifyPeerCertificate = nil // one live verified identity path below
		config.VerifyConnection = verify
		config.Certificates = []tls.Certificate{pair}
		config.SessionTicketsDisabled = true
		config.NextProtos = []string{"http/1.1"}
		return config, nil
	}
	config, err := build()
	if err != nil {
		return nil, err
	}
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if err := hello.Context().Err(); err != nil {
			return nil, err
		}
		return build()
	}
	return config, nil
}
