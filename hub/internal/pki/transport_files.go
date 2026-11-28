package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"time"
)

// ReadTransportBundle reads public TLS material through the same owner/path
// boundary as PKI configuration. It never imports it into ClientAuth trust.
func ReadTransportBundle(path string) ([]byte, error) { return readRegularFileNoSymlink(path) }
func ReadServerKeyPair(certPath, keyPath string) (tls.Certificate, error) {
	var empty tls.Certificate
	certPEM, err := readRegularFileNoSymlink(certPath)
	if err != nil {
		return empty, err
	}
	if err = ensureNoSymlinkChain(keyPath); err != nil {
		return empty, err
	}
	keyPEM, info, err := openRegularNoFollow(keyPath, 64*1024)
	if err != nil {
		return empty, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return empty, ErrInsecureKeyPermissions
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return empty, err
	}
	if len(pair.Certificate) == 0 {
		return empty, errors.New("missing ServerAuth leaf")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return empty, err
	}
	pair.Leaf = leaf
	return pair, nil
}

// ValidateServerAuthSeparation requires a separately trusted ServerAuth chain.
// Sharing even the root with ClientAuth machine identity is rejected.
func (a *IssuingAuthority) ValidateServerAuthSeparation(pair tls.Certificate, serverRoots *x509.CertPool, now time.Time) error {
	current, err := a.Current(now)
	if err != nil {
		return err
	}
	if pair.Leaf == nil || pair.Leaf.IsCA || pair.Leaf.KeyUsage&x509.KeyUsageCertSign != 0 || len(pair.Leaf.ExtKeyUsage) != 1 || pair.Leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(pair.Leaf.UnknownExtKeyUsage) != 0 {
		return errors.New("mTLS listener requires an exclusive ServerAuth certificate")
	}
	intermediates := x509.NewCertPool()
	for _, raw := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(raw)
		if err != nil {
			return err
		}
		intermediates.AddCert(cert)
	}
	chains, err := pair.Leaf.Verify(x509.VerifyOptions{Roots: serverRoots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	if err != nil {
		return errors.New("ServerAuth certificate does not verify against its separate HTTPS trust roots")
	}
	forbidden := map[string]bool{}
	for _, cert := range current.rootCertificates {
		forbidden[CertDERFingerprint(cert)] = true
	}
	for _, cert := range current.intermediateCerts {
		forbidden[CertDERFingerprint(cert)] = true
	}
	for _, chain := range chains {
		for _, cert := range chain {
			if forbidden[CertDERFingerprint(cert)] {
				return errors.New("ServerAuth and ClientAuth CA hierarchies must be separate")
			}
		}
	}
	return nil
}
