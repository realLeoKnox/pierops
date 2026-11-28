// Package pki implements the PierOps P10.2 two-tier X.509 certificate
// infrastructure (offline Root CA + online Issuing CA + short-lived Agent
// ClientAuth leaf certificates) using Go's standard cryptography libraries.
//
// Security invariants:
//   - Root CA private keys never enter the Hub container, database, or online runtime.
//   - Hub never auto-generates a Root CA on normal startup; when PKI is unconfigured,
//     Identity remains safely disabled without affecting monitoring or Fabric.
//   - All certificates use PureEd25519 signatures, 128-bit positive random serials,
//     strict BasicConstraints/MaxPathLen, and ClientAuth-only ExtendedKeyUsage
//     separated from Hub ServerAuth TLS certificates and Ed25519 ticket keys.
package pki

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	DefaultTrustDomain     = "pierops.internal"
	DefaultRootValidity    = 10 * 365 * 24 * time.Hour // 10 years
	DefaultIssuingValidity = 365 * 24 * time.Hour      // 1 year
	DefaultLeafValidity    = 72 * time.Hour            // 72 hours
	MaxLeafValidity        = 30 * 24 * time.Hour       // hard ceiling on leaf cert TTL
	MinIssuedValidity      = 5 * time.Minute           // minimum usable lifetime when clamping
	ClockSkewLeeway        = 30 * time.Second

	MaxCSRBytes     = 16 * 1024
	MaxCertPEMBytes = 64 * 1024

	pemTypeCertificate = "CERTIFICATE"
	pemTypeCSR         = "CERTIFICATE REQUEST"
	pemTypePKCS8Key    = "PRIVATE" + " KEY"
)

var (
	ErrDisabled                = errors.New("pierops pki is disabled (unconfigured)")
	ErrInvalidConfig           = errors.New("invalid pki configuration")
	ErrRootKeyForbiddenOnline  = errors.New("root CA private key is forbidden in online Hub runtime")
	ErrKeyReuseForbidden       = errors.New("pki key must not reuse Hub ticket signing key or parent CA key")
	ErrKeyCertMismatch         = errors.New("private key does not match certificate public key")
	ErrInsecureKeyPermissions  = errors.New("private key file permissions are too permissive (expected 0600)")
	ErrSymlinkForbidden        = errors.New("symlink is forbidden in pki key/certificate path")
	ErrFileAlreadyExists       = errors.New("target pki key or certificate file already exists; refusing overwrite")
	ErrCAExpired               = errors.New("CA certificate is expired or not yet valid")
	ErrValidityExceedsCA       = errors.New("requested certificate validity exceeds issuing CA expiration")
	ErrInvalidCAConstraints    = errors.New("invalid CA BasicConstraints, KeyUsage, EKU, or MaxPathLen")
	ErrOversizedCSR            = errors.New("CSR exceeds maximum permitted size or is empty")
	ErrMalformedCSR            = errors.New("malformed PEM or ASN.1 certificate signing request")
	ErrUnsupportedAlgorithm    = errors.New("unsupported public key or signature algorithm (Ed25519 required)")
	ErrInvalidCSRSignature     = errors.New("CSR proof-of-possession signature verification failed")
	ErrForbiddenCSRExtension   = errors.New("CSR contains forbidden CA or privileged extension")
	ErrForbiddenCSRSAN         = errors.New("CSR contains forbidden DNS, IP, email, or multi-URI SAN")
	ErrCSRIdentityMismatch     = errors.New("CSR subject or URI SAN conflicts with server-assigned node identity")
	ErrInvalidNodeIdentity     = errors.New("invalid node UUID or trust domain")
	ErrInvalidClientCert       = errors.New("client certificate failed chain, EKU, algorithm, or URI SAN verification")
	ErrIssuerRevoked           = errors.New("issuing CA is retired, revoked, or not in allowlist")
	ErrIdentityRevoked         = errors.New("node identity is revoked or suspended")
	ErrCertificateRevoked      = errors.New("node certificate is revoked")
	ErrUnregisteredCertificate = errors.New("certificate serial is not registered in Hub identity store")
	ErrRevocationIntegrityLost = errors.New("revocation ledger integrity lost or database rolled back; admin trust re-establishment required")
	ErrCrossNodeKeyReuse       = errors.New("public key is already bound to a different node identity")
	ErrIdentityConflict        = errors.New("node identity conflicts with existing trust domain")
)

// RootCAOptions configures offline Root CA generation.
type RootCAOptions struct {
	CommonName string
	Validity   time.Duration
	Now        time.Time
}

// GeneratedRootCA holds the newly created offline Root CA keypair and certificate.
type GeneratedRootCA struct {
	Certificate    *x509.Certificate
	CertificatePEM []byte
	PrivateKey     ed25519.PrivateKey
	PrivateKeyPEM  []byte
	SerialNumber   string
	CAID           string
}

// IssueCAOptions configures offline Root CA signing of an Issuing CA CSR.
type IssueCAOptions struct {
	CommonName    string
	Validity      time.Duration
	ClampToParent bool
	Now           time.Time
}

// IssuedCA holds a signed Issuing CA certificate and metadata (no private key).
type IssuedCA struct {
	Certificate    *x509.Certificate
	CertificatePEM []byte
	SerialNumber   string
	CAID           string
	NotBefore      time.Time
	NotAfter       time.Time
}

// GenerateRootCA creates an offline self-signed Ed25519 Root CA (`IsCA=true`,
// `MaxPathLen=1`, `CertSign|CRLSign`, `ClientAuth` EKU, default 10-year TTL).
// This function is strictly for the offline `pierops-pki` CLI and tests; Hub
// runtime code never invokes it.
func GenerateRootCA(opts RootCAOptions) (*GeneratedRootCA, error) {
	now := opts.Now.UTC()
	if opts.Now.IsZero() {
		now = time.Now().UTC()
	}
	validity := opts.Validity
	if validity <= 0 {
		validity = DefaultRootValidity
	}
	if validity < MinIssuedValidity {
		return nil, errors.New("root CA validity is too short")
	}
	cn := strings.TrimSpace(opts.CommonName)
	if cn == "" {
		cn = "PierOps Offline Root CA"
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate root Ed25519 key: %w", err)
	}
	ski, err := computeSubjectKeyID(pub)
	if err != nil {
		return nil, err
	}
	serial, serialHex, err := NewSerialNumber()
	if err != nil {
		return nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"PierOps"},
			CommonName:   cn,
		},
		NotBefore:             now.Add(-ClockSkewLeeway),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
		MaxPathLenZero:        false,
		SubjectKeyId:          ski,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return nil, fmt.Errorf("create root CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: der})
	keyPEM, err := MarshalEd25519PrivateKeyPEM(priv)
	if err != nil {
		return nil, err
	}
	return &GeneratedRootCA{
		Certificate:    cert,
		CertificatePEM: certPEM,
		PrivateKey:     priv,
		PrivateKeyPEM:  keyPEM,
		SerialNumber:   serialHex,
		CAID:           AuthorityID(cert),
	}, nil
}

// GenerateIssuingCSR generates a fresh Ed25519 private key and PKCS#10 CSR for
// an online Issuing CA slot so the Issuing CA private key never has to be
// created on the airgapped Root CA machine.
func GenerateIssuingCSR(commonName string) (privKeyPEM []byte, csrPEM []byte, err error) {
	cn := strings.TrimSpace(commonName)
	if cn == "" {
		cn = "PierOps Issuing CA"
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate issuing Ed25519 key: %w", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{
			Organization: []string{"PierOps"},
			CommonName:   cn,
		},
	}, priv)
	if err != nil {
		return nil, nil, fmt.Errorf("create issuing CSR: %w", err)
	}
	privPEM, err := MarshalEd25519PrivateKeyPEM(priv)
	if err != nil {
		return nil, nil, err
	}
	return privPEM, pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: csrDER}), nil
}

// SignIssuingCA validates an Issuing CA CSR and signs an intermediate CA
// certificate (`IsCA=true`, `MaxPathLen=0`, `MaxPathLenZero=true`,
// `CertSign|CRLSign`, `ClientAuth` EKU) using the offline Root CA.
func SignIssuingCA(rootCert *x509.Certificate, rootKey ed25519.PrivateKey, csrPEM []byte, opts IssueCAOptions) (*IssuedCA, error) {
	if rootCert == nil || len(rootKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: missing root CA certificate or key", ErrInvalidCAConstraints)
	}
	now := opts.Now.UTC()
	if opts.Now.IsZero() {
		now = time.Now().UTC()
	}
	if err := validateRootCACert(rootCert, now); err != nil {
		return nil, err
	}
	rootPub, ok := rootCert.PublicKey.(ed25519.PublicKey)
	if !ok || !rootKey.Public().(ed25519.PublicKey).Equal(rootPub) {
		return nil, ErrKeyCertMismatch
	}

	csr, pub, err := parseAndCheckEd25519CSR(csrPEM)
	if err != nil {
		return nil, err
	}
	if pub.Equal(rootPub) {
		return nil, fmt.Errorf("%w: issuing CA must not share the Root CA keypair", ErrKeyReuseForbidden)
	}

	validity := opts.Validity
	if validity <= 0 {
		validity = DefaultIssuingValidity
	}
	if validity < MinIssuedValidity {
		return nil, errors.New("issuing CA validity is too short")
	}
	notBefore := now.Add(-ClockSkewLeeway)
	if notBefore.Before(rootCert.NotBefore) {
		notBefore = rootCert.NotBefore
	}
	notAfter := now.Add(validity)
	if notAfter.After(rootCert.NotAfter) {
		if !opts.ClampToParent {
			return nil, fmt.Errorf("%w: issuing CA not_after %s exceeds root CA %s", ErrValidityExceedsCA, notAfter.Format(time.RFC3339), rootCert.NotAfter.Format(time.RFC3339))
		}
		if rootCert.NotAfter.Sub(now) < MinIssuedValidity {
			return nil, fmt.Errorf("%w: remaining root CA lifetime is below minimum threshold", ErrValidityExceedsCA)
		}
		notAfter = rootCert.NotAfter
	}

	cn := strings.TrimSpace(opts.CommonName)
	if cn == "" {
		cn = strings.TrimSpace(csr.Subject.CommonName)
	}
	if cn == "" {
		cn = "PierOps Issuing CA"
	}

	ski, err := computeSubjectKeyID(pub)
	if err != nil {
		return nil, err
	}
	serial, serialHex, err := NewSerialNumber()
	if err != nil {
		return nil, err
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"PierOps"},
			CommonName:   cn,
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		SubjectKeyId:          ski,
		AuthorityKeyId:        rootCert.SubjectKeyId,
	}
	if cn == rootCert.Subject.CommonName {
		tmpl.Subject.CommonName = cn + " (Issuing)"
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, rootCert, pub, rootKey)
	if err != nil {
		return nil, fmt.Errorf("sign issuing CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: der})
	return &IssuedCA{
		Certificate:    cert,
		CertificatePEM: certPEM,
		SerialNumber:   serialHex,
		CAID:           AuthorityID(cert),
		NotBefore:      cert.NotBefore.UTC(),
		NotAfter:       cert.NotAfter.UTC(),
	}, nil
}

// NewSerialNumber generates a cryptographically random positive 128-bit X.509
// serial number in `[2^64, 2^127 - 1]` and its canonical 32-hex representation.
func NewSerialNumber() (*big.Int, string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return nil, "", fmt.Errorf("generate certificate serial: %w", err)
	}
	// Clear sign bit (strictly positive ASN.1 INTEGER <= 16 octets) and set one
	// high bit so serials always have at least 126 bits of magnitude/entropy.
	buf[0] &= 0x7f
	buf[0] |= 0x40
	serial := new(big.Int).SetBytes(buf[:])
	return serial, CanonicalSerialHex(serial), nil
}

// CanonicalSerialHex formats a positive X.509 serial number as lowercase hex.
func CanonicalSerialHex(serial *big.Int) string {
	if serial == nil || serial.Sign() <= 0 {
		return ""
	}
	return fmt.Sprintf("%032x", serial)
}

// PublicKeyFingerprint computes `sha256:<64-hex>` over the PKIX SPKI DER of an
// Ed25519 public key.
func PublicKeyFingerprint(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", ErrUnsupportedAlgorithm
	}
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(spki)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// CertDERFingerprint computes `sha256:<64-hex>` over the full raw X.509 DER
// encoding of a certificate.
func CertDERFingerprint(cert *x509.Certificate) string {
	if cert == nil || len(cert.Raw) == 0 {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// AuthorityID returns a stable lowercase hex identifier for a CA certificate
// (preferring its X.509 SubjectKeyId, falling back to truncated SPKI SHA-256).
func AuthorityID(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	if len(cert.SubjectKeyId) > 0 {
		return hex.EncodeToString(cert.SubjectKeyId)
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:20])
}

func computeSubjectKeyID(pub ed25519.PublicKey) ([]byte, error) {
	spki, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(spki)
	out := make([]byte, 20)
	copy(out, sum[:20])
	return out, nil
}

// MarshalEd25519PrivateKeyPEM encodes an Ed25519 private key as PKCS#8 PEM.
func MarshalEd25519PrivateKeyPEM(priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, ErrUnsupportedAlgorithm
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: pemTypePKCS8Key, Bytes: der}), nil
}

// ParseEd25519PrivateKeyPEM strictly parses a single PKCS#8 PEM Ed25519 key.
func ParseEd25519PrivateKeyPEM(raw []byte) (ed25519.PrivateKey, error) {
	if len(raw) == 0 || len(raw) > MaxCSRBytes {
		return nil, errors.New("invalid private key PEM size")
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != pemTypePKCS8Key || len(block.Headers) > 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return nil, errors.New("expected single unencrypted PKCS#8 PEM private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 private key: %w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok || len(priv) != ed25519.PrivateKeySize {
		return nil, ErrUnsupportedAlgorithm
	}
	return priv, nil
}

// ParseSingleCertificatePEM parses exactly one PEM-encoded X.509 certificate.
func ParseSingleCertificatePEM(raw []byte) (*x509.Certificate, error) {
	certs, err := ParseCertificateBundlePEM(raw)
	if err != nil {
		return nil, err
	}
	if len(certs) != 1 {
		return nil, fmt.Errorf("expected exactly 1 certificate in PEM, got %d", len(certs))
	}
	return certs[0], nil
}

// ParseCertificateBundlePEM parses one or more concatenated PEM certificates,
// rejecting non-certificate blocks or trailing non-PEM data.
func ParseCertificateBundlePEM(raw []byte) ([]*x509.Certificate, error) {
	if len(raw) == 0 || len(raw) > MaxCertPEMBytes {
		return nil, errors.New("certificate PEM bundle is empty or exceeds size limit")
	}
	var certs []*x509.Certificate
	rest := raw
	for len(strings.TrimSpace(string(rest))) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("malformed PEM block in certificate bundle")
		}
		if block.Type != pemTypeCertificate || len(block.Headers) > 0 {
			return nil, fmt.Errorf("unexpected PEM block type %q in certificate bundle", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse X.509 certificate: %w", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificates found in PEM bundle")
	}
	return certs, nil
}

func validateRootCACert(cert *x509.Certificate, now time.Time) error {
	if cert == nil || !cert.BasicConstraintsValid || !cert.IsCA {
		return fmt.Errorf("%w: certificate is not a CA", ErrInvalidCAConstraints)
	}
	if cert.SignatureAlgorithm != x509.PureEd25519 || cert.PublicKeyAlgorithm != x509.Ed25519 {
		return ErrUnsupportedAlgorithm
	}
	if (cert.KeyUsage & x509.KeyUsageCertSign) == 0 {
		return fmt.Errorf("%w: root CA lacks KeyUsageCertSign", ErrInvalidCAConstraints)
	}
	if cert.MaxPathLenZero || (cert.MaxPathLen >= 0 && cert.MaxPathLen < 1) {
		return fmt.Errorf("%w: root CA MaxPathLen must allow at least 1 intermediate CA", ErrInvalidCAConstraints)
	}
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return ErrCAExpired
	}
	if err := cert.CheckSignatureFrom(cert); err != nil {
		return fmt.Errorf("%w: root CA is not validly self-signed: %v", ErrInvalidCAConstraints, err)
	}
	return nil
}
