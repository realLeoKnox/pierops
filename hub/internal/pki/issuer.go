package pki

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	EnvPKIDir         = "PIEROPS_PKI_DIR"
	EnvIssuingCert    = "PIEROPS_PKI_ISSUING_CERT"
	EnvIssuingKey     = "PIEROPS_PKI_ISSUING_KEY"
	EnvClientCABundle = "PIEROPS_PKI_CLIENT_CA_BUNDLE"
	EnvTrustDomain    = "PIEROPS_PKI_TRUST_DOMAIN"
)

// AuthorityConfig configures the Hub's online Issuing CA and client trust bundle.
type AuthorityConfig struct {
	PKIDir               string
	Generation           string
	TrustDomain          string
	IssuingCertPath      string
	IssuingKeyPath       string
	ClientCABundlePath   string
	IssuerRegistryPath   string
	RevocationLedgerPath string
	ForbiddenPublicKey   ed25519.PublicKey
}

// IssueRequest specifies server-trusted parameters for minting an Agent leaf cert.
type IssueRequest struct {
	NodeUUID  string
	CSRPEM    []byte
	TTL       time.Duration
	ClampToCA bool
	Now       time.Time
}

// IssuedCertificate contains ONLY public X.509 certificate material and audit
// metadata. Agent private keys are never generated, seen, or stored by Hub.
type IssuedCertificate struct {
	NodeUUID             string    `json:"node_uuid"`
	TrustDomain          string    `json:"trust_domain"`
	URISAN               string    `json:"uri_san"`
	SerialNumber         string    `json:"serial_number"`
	PublicKeyFingerprint string    `json:"public_key_fingerprint"`
	CertFingerprint      string    `json:"cert_fingerprint"`
	IssuingCAID          string    `json:"issuing_ca_id"`
	IssuedAt             time.Time `json:"issued_at"`
	NotBefore            time.Time `json:"not_before"`
	NotAfter             time.Time `json:"not_after"`
	CertificatePEM       []byte    `json:"certificate_pem"`
	ChainPEM             []byte    `json:"chain_pem"`
}

// VerifiedIdentity represents a peer leaf certificate that passed cryptographic
// 3-tier chain verification, algorithm/EKU policy, and SPIFFE URI extraction.
type VerifiedIdentity struct {
	NodeUUID             string
	TrustDomain          string
	URISAN               string
	SerialNumber         string
	PublicKeyFingerprint string
	CertFingerprint      string
	IssuingCAID          string
	NotBefore            time.Time
	NotAfter             time.Time
}

// IssuingAuthority holds the online Issuing CA keypair and client trust pools.
type IssuingAuthority struct {
	trustDomain          string
	issuingCert          *x509.Certificate
	issuingCertPEM       []byte
	issuingKey           ed25519.PrivateKey
	issuingCAID          string
	rootPool             *x509.CertPool
	rootCertificates     []*x509.Certificate
	intermediateCerts    []*x509.Certificate
	allowedIssuingDERs   map[string]struct{}
	revokedIssuingIDs    map[string]struct{}
	revocationLedgerPath string
	sourceConfig         AuthorityConfig
	serialGen            func() (*big.Int, string, error)
}

// LoadIssuingAuthority loads and strictly validates an online Issuing CA from disk.
// Any permission error, symlink, key/cert mismatch, Root CA key presence,
// ticket-key reuse, invalid BasicConstraints/MaxPathLen, or expiry fails closed.
func LoadIssuingAuthority(cfg AuthorityConfig, now time.Time) (*IssuingAuthority, error) {
	var reg *IssuerRegistry
	if strings.TrimSpace(cfg.IssuerRegistryPath) != "" {
		loaded, err := loadIssuerRegistry(cfg.IssuerRegistryPath)
		if err != nil {
			return nil, err
		}
		reg = loaded
	}
	return loadIssuingAuthorityWithRegistry(cfg, reg, now)
}

func loadIssuingAuthorityWithRegistry(cfg AuthorityConfig, reg *IssuerRegistry, now time.Time) (*IssuingAuthority, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	td, err := ValidateTrustDomain(cfg.TrustDomain)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.IssuingCertPath) == "" ||
		strings.TrimSpace(cfg.IssuingKeyPath) == "" ||
		strings.TrimSpace(cfg.ClientCABundlePath) == "" {
		return nil, fmt.Errorf("%w: issuing cert, issuing key, and client CA bundle paths are all required", ErrInvalidConfig)
	}

	keyRaw, err := readPrivateKeyFile0600(cfg.IssuingKeyPath)
	if err != nil {
		return nil, err
	}
	issuingKey, err := ParseEd25519PrivateKeyPEM(keyRaw)
	if err != nil {
		return nil, fmt.Errorf("parse issuing key: %w", err)
	}

	certRaw, err := readRegularFileNoSymlink(cfg.IssuingCertPath)
	if err != nil {
		return nil, fmt.Errorf("read issuing certificate: %w", err)
	}
	issuingCert, err := ParseSingleCertificatePEM(certRaw)
	if err != nil {
		return nil, fmt.Errorf("parse issuing certificate: %w", err)
	}

	// Enforce offline Root CA boundary: Hub MUST refuse a self-signed Root CA key!
	if bytes.Equal(issuingCert.RawIssuer, issuingCert.RawSubject) || issuingCert.CheckSignatureFrom(issuingCert) == nil {
		return nil, ErrRootKeyForbiddenOnline
	}

	issuingPub, ok := issuingCert.PublicKey.(ed25519.PublicKey)
	if !ok || !issuingKey.Public().(ed25519.PublicKey).Equal(issuingPub) {
		return nil, ErrKeyCertMismatch
	}
	if len(cfg.ForbiddenPublicKey) == ed25519.PublicKeySize && issuingPub.Equal(cfg.ForbiddenPublicKey) {
		return nil, ErrKeyReuseForbidden
	}

	if err := validateIssuingCACert(issuingCert, now); err != nil {
		return nil, err
	}

	revokedIssuingIDs := make(map[string]struct{})
	retiredOrRevokedFP := make(map[string]struct{})
	if reg != nil {
		for _, rec := range reg.Issuers {
			if rec.Status == IssuingStatusRevoked {
				revokedIssuingIDs[rec.CAID] = struct{}{}
				retiredOrRevokedFP[rec.CertSHA256] = struct{}{}
			} else if rec.Status == IssuingStatusRetired {
				retiredOrRevokedFP[rec.CertSHA256] = struct{}{}
			}
		}
	}
	if ledger, lErr := loadRevocationLedger(cfg.RevocationLedgerPath); lErr == nil && ledger != nil {
		for caID := range ledger.RevokedIssuers {
			revokedIssuingIDs[caID] = struct{}{}
		}
	} else if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
		return nil, lErr
	}
	activeCAID := AuthorityID(issuingCert)
	activeFP := CertDERFingerprint(issuingCert)
	if _, rev := revokedIssuingIDs[activeCAID]; rev {
		return nil, fmt.Errorf("%w: active issuing CA %s is revoked", ErrIssuerRevoked, activeCAID)
	}
	if _, ret := retiredOrRevokedFP[activeFP]; ret {
		return nil, fmt.Errorf("%w: active issuing CA %s is retired or revoked", ErrIssuerRevoked, activeCAID)
	}

	bundleRaw, err := readRegularFileNoSymlink(cfg.ClientCABundlePath)
	if err != nil {
		return nil, fmt.Errorf("read client CA bundle: %w", err)
	}
	bundleCerts, err := ParseCertificateBundlePEM(bundleRaw)
	if err != nil {
		return nil, fmt.Errorf("parse client CA bundle: %w", err)
	}

	rootPool := x509.NewCertPool()
	rootCount := 0
	var rootCertificates []*x509.Certificate
	var intermediates []*x509.Certificate
	seenInter := make(map[string]struct{})
	allowedIssuingDERs := make(map[string]struct{})

	for _, c := range bundleCerts {
		if !c.BasicConstraintsValid || !c.IsCA {
			return nil, fmt.Errorf("%w: non-CA certificate present in client CA bundle", ErrInvalidCAConstraints)
		}
		if c.SignatureAlgorithm != x509.PureEd25519 || c.PublicKeyAlgorithm != x509.Ed25519 {
			return nil, ErrUnsupportedAlgorithm
		}
		if bytes.Equal(c.RawIssuer, c.RawSubject) {
			if err := validateRootCACert(c, now); err != nil {
				return nil, fmt.Errorf("invalid root CA in bundle: %w", err)
			}
			if len(cfg.ForbiddenPublicKey) == ed25519.PublicKeySize {
				if rPub, ok := c.PublicKey.(ed25519.PublicKey); ok && rPub.Equal(cfg.ForbiddenPublicKey) {
					return nil, ErrKeyReuseForbidden
				}
			}
			rootPool.AddCert(c)
			rootCertificates = append(rootCertificates, c)
			rootCount++
		} else {
			if !c.MaxPathLenZero || c.MaxPathLen != 0 || (c.KeyUsage&x509.KeyUsageCertSign) == 0 {
				return nil, fmt.Errorf("%w: intermediate CA in bundle must enforce MaxPathLen=0", ErrInvalidCAConstraints)
			}
			if !now.Before(c.NotAfter) {
				// Skip already-expired historical intermediates in bundle while keeping valid ones.
				continue
			}
			fp := CertDERFingerprint(c)
			caID := AuthorityID(c)
			if reg != nil {
				allowed := false
				for _, record := range reg.Issuers {
					if record.CAID == caID && record.CertSHA256 == fp && (record.Status == IssuingStatusActive || record.Status == IssuingStatusOverlap) {
						allowed = true
						break
					}
				}
				if !allowed {
					return nil, fmt.Errorf("%w: bundle contains an unallowlisted issuing CA", ErrIssuerRevoked)
				}
			}

			if _, rev := revokedIssuingIDs[caID]; rev {
				continue
			}
			if _, ret := retiredOrRevokedFP[fp]; ret {
				continue
			}
			if _, dup := seenInter[fp]; !dup {
				seenInter[fp] = struct{}{}
				allowedIssuingDERs[fp] = struct{}{}
				intermediates = append(intermediates, c)
			}
		}
	}
	if rootCount == 0 {
		return nil, fmt.Errorf("%w: client CA bundle contains no valid Root CA", ErrInvalidCAConstraints)
	}
	if _, ok := seenInter[activeFP]; !ok {
		allowedIssuingDERs[activeFP] = struct{}{}
		intermediates = append(intermediates, issuingCert)
	}

	// Verify active Issuing CA chains cleanly to the offline Root CA pool!
	if _, err := issuingCert.Verify(x509.VerifyOptions{
		Roots:       rootPool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return nil, fmt.Errorf("%w: issuing CA failed chain verification against root bundle: %v", ErrInvalidCAConstraints, err)
	}

	normIssuingPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: issuingCert.Raw})
	privCopy := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
	copy(privCopy, issuingKey)

	return &IssuingAuthority{
		sourceConfig:         cfg,
		trustDomain:          td,
		issuingCert:          issuingCert,
		issuingCertPEM:       normIssuingPEM,
		issuingKey:           privCopy,
		issuingCAID:          activeCAID,
		rootPool:             rootPool,
		rootCertificates:     rootCertificates,
		intermediateCerts:    intermediates,
		allowedIssuingDERs:   allowedIssuingDERs,
		revokedIssuingIDs:    revokedIssuingIDs,
		revocationLedgerPath: cfg.RevocationLedgerPath,
		serialGen:            NewSerialNumber,
	}, nil
}

func (a *IssuingAuthority) TrustDomain() string                   { return a.trustDomain }
func (a *IssuingAuthority) IssuingCAID() string                   { return a.issuingCAID }
func (a *IssuingAuthority) IssuingCertificate() *x509.Certificate { return a.issuingCert }

// IssueNodeCertificate validates the Agent CSR and mints a short-lived
// ClientAuth-only X.509 v3 leaf certificate. All Subject, SAN, KeyUsage, EKU,
// and BasicConstraints fields are constructed exclusively from server-trusted
// identity context; CSR extensions are never copied.
func (a *IssuingAuthority) IssueNodeCertificate(req IssueRequest) (*IssuedCertificate, error) {
	current, err := a.Current(req.Now)
	if err != nil {
		return nil, err
	}
	return current.issueNodeCertificateSnapshot(req)
}
func (a *IssuingAuthority) issueNodeCertificateSnapshot(req IssueRequest) (*IssuedCertificate, error) {
	if a == nil {
		return nil, ErrDisabled
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	if now.Before(a.issuingCert.NotBefore) || !now.Before(a.issuingCert.NotAfter) {
		return nil, ErrCAExpired
	}

	nodeID, err := ValidateNodeUUID(req.NodeUUID)
	if err != nil {
		return nil, err
	}
	spiffeURI, err := BuildNodeSPIFFEURI(a.trustDomain, nodeID)
	if err != nil {
		return nil, err
	}
	validatedCSR, err := ValidateNodeCSR(req.CSRPEM, a.trustDomain, nodeID)
	if err != nil {
		return nil, err
	}
	if validatedCSR.PublicKey.Equal(a.issuingCert.PublicKey) {
		return nil, fmt.Errorf("%w: node CSR must not use the Issuing CA public key", ErrKeyReuseForbidden)
	}

	ttl := req.TTL
	if ttl == 0 {
		ttl = DefaultLeafValidity
	}
	if ttl < MinIssuedValidity || ttl > MaxLeafValidity {
		return nil, fmt.Errorf("requested leaf certificate TTL %s outside permitted range [%s, %s]", ttl, MinIssuedValidity, MaxLeafValidity)
	}

	notBefore := now.Add(-ClockSkewLeeway)
	if notBefore.Before(a.issuingCert.NotBefore) {
		notBefore = a.issuingCert.NotBefore
	}
	notAfter := now.Add(ttl)
	if notAfter.After(a.issuingCert.NotAfter) {
		if !req.ClampToCA {
			return nil, fmt.Errorf("%w: leaf not_after %s exceeds issuing CA %s", ErrValidityExceedsCA, notAfter.Format(time.RFC3339), a.issuingCert.NotAfter.Format(time.RFC3339))
		}
		if a.issuingCert.NotAfter.Sub(now) < MinIssuedValidity {
			return nil, fmt.Errorf("%w: remaining issuing CA lifetime is below minimum threshold", ErrValidityExceedsCA)
		}
		notAfter = a.issuingCert.NotAfter
	}

	ski, err := computeSubjectKeyID(validatedCSR.PublicKey)
	if err != nil {
		return nil, err
	}
	serial, serialHex, err := a.serialGen()
	if err != nil {
		return nil, err
	}
	if serial == nil || serial.Sign() <= 0 || serialHex == "" {
		return nil, errors.New("invalid certificate serial generated")
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"PierOps Node"},
			CommonName:   nodeID,
		},
		URIs:                  []*url.URL{spiffeURI},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SubjectKeyId:          ski,
		AuthorityKeyId:        a.issuingCert.SubjectKeyId,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.issuingCert, validatedCSR.PublicKey, a.issuingKey)
	if err != nil {
		return nil, fmt.Errorf("sign node leaf certificate: %w", err)
	}
	leafCert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse signed leaf certificate: %w", err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: der})
	chainPEM := make([]byte, 0, len(leafPEM)+len(a.issuingCertPEM))
	chainPEM = append(chainPEM, leafPEM...)
	chainPEM = append(chainPEM, a.issuingCertPEM...)

	return &IssuedCertificate{
		NodeUUID:             nodeID,
		TrustDomain:          a.trustDomain,
		URISAN:               spiffeURI.String(),
		SerialNumber:         serialHex,
		PublicKeyFingerprint: validatedCSR.PublicKeyFingerprint,
		CertFingerprint:      CertDERFingerprint(leafCert),
		IssuingCAID:          a.issuingCAID,
		IssuedAt:             now,
		NotBefore:            leafCert.NotBefore.UTC(),
		NotAfter:             leafCert.NotAfter.UTC(),
		CertificatePEM:       leafPEM,
		ChainPEM:             chainPEM,
	}, nil
}

// VerifyClientCertificatePEM verifies a PEM-encoded client leaf (+ optional
// intermediate chain) against the authority's offline Root CA trust pool and
// active/overlapping Issuing CA pool.
func (a *IssuingAuthority) VerifyClientCertificatePEM(chainPEM []byte, now time.Time) (*VerifiedIdentity, error) {
	certs, err := ParseCertificateBundlePEM(chainPEM)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidClientCert, err)
	}
	rawDERs := make([][]byte, 0, len(certs))
	for _, c := range certs {
		rawDERs = append(rawDERs, c.Raw)
	}
	return a.VerifyClientCertificateChain(rawDERs, now)
}

// VerifyClientCertificateChain performs full X.509 3-tier verification:
//   - Leaf is NOT a CA, uses PureEd25519, has DigitalSignature only (no CertSign),
//     has EXCLUSIVELY ClientAuth EKU (rejecting ServerAuth or Any EKU), and has
//     no DNS/IP/Email SANs.
//   - Leaf carries exactly 1 SPIFFE URI SAN matching `spiffe://<trust_domain>/node/<uuid>`.
//   - Verifies a 3-certificate chain (`Leaf -> Issuing CA -> Root CA`) where the
//     Issuing CA enforces `MaxPathLen=0` (`MaxPathLenZero=true`).
func (a *IssuingAuthority) VerifyClientCertificateChain(certDERs [][]byte, now time.Time) (*VerifiedIdentity, error) {
	current, err := a.Current(now)
	if err != nil {
		return nil, err
	}
	return current.verifyClientCertificateChainSnapshot(certDERs, now)
}
func (a *IssuingAuthority) verifyClientCertificateChainSnapshot(certDERs [][]byte, now time.Time) (*VerifiedIdentity, error) {
	if a == nil {
		return nil, ErrDisabled
	}
	if len(certDERs) == 0 || len(certDERs) > 5 {
		return nil, fmt.Errorf("%w: invalid certificate chain length %d", ErrInvalidClientCert, len(certDERs))
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	certs := make([]*x509.Certificate, 0, len(certDERs))
	for _, der := range certDERs {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("%w: parse certificate: %v", ErrInvalidClientCert, err)
		}
		certs = append(certs, c)
	}
	leaf := certs[0]
	if leaf.IsCA {
		return nil, fmt.Errorf("%w: leaf certificate must not be a CA", ErrInvalidClientCert)
	}
	if leaf.SignatureAlgorithm != x509.PureEd25519 || leaf.PublicKeyAlgorithm != x509.Ed25519 {
		return nil, ErrUnsupportedAlgorithm
	}
	if leaf.KeyUsage != x509.KeyUsageDigitalSignature {
		return nil, fmt.Errorf("%w: leaf certificate has invalid KeyUsage", ErrInvalidClientCert)
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || len(leaf.UnknownExtKeyUsage) > 0 {
		return nil, fmt.Errorf("%w: leaf certificate must carry exclusively ClientAuth EKU", ErrInvalidClientCert)
	}
	if len(leaf.DNSNames) > 0 || len(leaf.IPAddresses) > 0 || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) != 1 {
		return nil, fmt.Errorf("%w: leaf certificate must carry a single SPIFFE URI SAN only", ErrInvalidClientCert)
	}
	td, nodeID, err := ParseNodeSPIFFEURI(leaf.URIs[0], a.trustDomain)
	if err != nil {
		return nil, err
	}
	if leaf.SerialNumber == nil || leaf.SerialNumber.Sign() <= 0 {
		return nil, fmt.Errorf("%w: leaf certificate has non-positive serial number", ErrInvalidClientCert)
	}

	// Check live revocation ledger (if configured) so runtime Issuing CA revocations
	// take effect immediately even before authority reload.
	liveRevokedIssuers := make(map[string]struct{}, len(a.revokedIssuingIDs))
	for k := range a.revokedIssuingIDs {
		liveRevokedIssuers[k] = struct{}{}
	}
	if a.revocationLedgerPath != "" {
		ledger, lErr := loadRevocationLedger(a.revocationLedgerPath)
		if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
			return nil, lErr
		}
		if ledger != nil {
			for caID := range ledger.RevokedIssuers {
				liveRevokedIssuers[caID] = struct{}{}
			}
		}
	}

	// Strict Issuing CA allowlist: peer-supplied intermediate certificates are NEVER
	// blindly trusted just because they chain to the Root CA. Any retired, revoked,
	// or unallowlisted intermediate presented by a client is rejected immediately.
	interPool := x509.NewCertPool()
	for _, ic := range a.intermediateCerts {
		if _, rev := liveRevokedIssuers[AuthorityID(ic)]; rev {
			continue
		}
		interPool.AddCert(ic)
	}
	for _, peerCert := range certs[1:] {
		if !peerCert.BasicConstraintsValid || !peerCert.IsCA || !peerCert.MaxPathLenZero || peerCert.MaxPathLen != 0 {
			return nil, fmt.Errorf("%w: peer intermediate CA violates BasicConstraints/MaxPathLen=0", ErrInvalidClientCert)
		}
		if peerCert.SignatureAlgorithm != x509.PureEd25519 || peerCert.PublicKeyAlgorithm != x509.Ed25519 {
			return nil, ErrUnsupportedAlgorithm
		}
		peerCAID := AuthorityID(peerCert)
		if _, rev := liveRevokedIssuers[peerCAID]; rev {
			return nil, fmt.Errorf("%w: client presented revoked issuing CA %s", ErrIssuerRevoked, peerCAID)
		}
		if _, allowed := a.allowedIssuingDERs[CertDERFingerprint(peerCert)]; !allowed {
			return nil, fmt.Errorf("%w: client presented retired or unallowlisted issuing CA %s", ErrIssuerRevoked, peerCAID)
		}
	}

	chains, err := leaf.Verify(x509.VerifyOptions{
		Roots:         a.rootPool,
		Intermediates: interPool,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidClientCert, err)
	}

	var matchedIssuing *x509.Certificate
	for _, ch := range chains {
		// Strict 2-tier CA hierarchy: Leaf (0) -> Issuing CA (1) -> Root CA (2).
		if len(ch) != 3 {
			continue
		}
		issuing := ch[1]
		root := ch[2]
		if !issuing.IsCA || !issuing.MaxPathLenZero || issuing.MaxPathLen != 0 || issuing.SignatureAlgorithm != x509.PureEd25519 {
			continue
		}
		if !root.IsCA || root.SignatureAlgorithm != x509.PureEd25519 {
			continue
		}
		if _, rev := liveRevokedIssuers[AuthorityID(issuing)]; rev {
			continue
		}
		if _, allowed := a.allowedIssuingDERs[CertDERFingerprint(issuing)]; !allowed {
			continue
		}
		matchedIssuing = issuing
		break
	}
	if matchedIssuing == nil {
		return nil, fmt.Errorf("%w: certificate did not chain through an active/overlap allowlisted Issuing->Root hierarchy", ErrIssuerRevoked)
	}

	leafPub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, ErrUnsupportedAlgorithm
	}
	fp, err := PublicKeyFingerprint(leafPub)
	if err != nil {
		return nil, err
	}
	return &VerifiedIdentity{
		NodeUUID:             nodeID,
		TrustDomain:          td,
		URISAN:               leaf.URIs[0].String(),
		SerialNumber:         CanonicalSerialHex(leaf.SerialNumber),
		PublicKeyFingerprint: fp,
		CertFingerprint:      CertDERFingerprint(leaf),
		IssuingCAID:          AuthorityID(matchedIssuing),
		NotBefore:            leaf.NotBefore.UTC(),
		NotAfter:             leaf.NotAfter.UTC(),
	}, nil
}

// ServerClientTLSConfig constructs a TLS 1.3 client-certificate verification
// config dedicated to PierOps Agent mTLS (strictly separate from Hub ServerAuth
// certificate configuration; ready for P10.4 integration without opening a
// listener in P10.2).
func (a *IssuingAuthority) ServerClientTLSConfig(statusCheck func(*VerifiedIdentity) error) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		MaxVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  a.rootPool,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			id, err := a.VerifyClientCertificateChain(rawCerts, time.Now().UTC())
			if err != nil {
				return err
			}
			if statusCheck != nil {
				return statusCheck(id)
			}
			return nil
		},
	}
}

func validateIssuingCACert(cert *x509.Certificate, now time.Time) error {
	if cert == nil || !cert.BasicConstraintsValid || !cert.IsCA {
		return fmt.Errorf("%w: issuing certificate is not a CA", ErrInvalidCAConstraints)
	}
	if !cert.MaxPathLenZero || cert.MaxPathLen != 0 {
		return fmt.Errorf("%w: issuing CA must set MaxPathLen=0 (MaxPathLenZero=true)", ErrInvalidCAConstraints)
	}
	if cert.SignatureAlgorithm != x509.PureEd25519 || cert.PublicKeyAlgorithm != x509.Ed25519 {
		return ErrUnsupportedAlgorithm
	}
	if (cert.KeyUsage & x509.KeyUsageCertSign) == 0 {
		return fmt.Errorf("%w: issuing CA lacks KeyUsageCertSign", ErrInvalidCAConstraints)
	}
	for _, eku := range cert.ExtKeyUsage {
		if eku == x509.ExtKeyUsageServerAuth || eku == x509.ExtKeyUsageAny {
			return fmt.Errorf("%w: issuing CA must not permit ServerAuth or Any EKU", ErrInvalidCAConstraints)
		}
	}
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return ErrCAExpired
	}
	return nil
}

// ConfigFromEnv inspects environment variables to determine whether PKI is
// unconfigured (returns `configured=false, err=nil` so Hub keeps PKI disabled)
// or configured (validating completeness and returning `AuthorityConfig`).
func ConfigFromEnv(forbiddenPubKey ed25519.PublicKey) (AuthorityConfig, bool, error) {
	pkiDir := strings.TrimSpace(os.Getenv(EnvPKIDir))
	certPath := strings.TrimSpace(os.Getenv(EnvIssuingCert))
	keyPath := strings.TrimSpace(os.Getenv(EnvIssuingKey))
	bundlePath := strings.TrimSpace(os.Getenv(EnvClientCABundle))
	trustDomain := strings.TrimSpace(os.Getenv(EnvTrustDomain))

	if pkiDir == "" && certPath == "" && keyPath == "" && bundlePath == "" {
		return AuthorityConfig{}, false, nil
	}
	if pkiDir != "" {
		if certPath != "" || keyPath != "" || bundlePath != "" {
			return AuthorityConfig{}, true, fmt.Errorf("%w: set either %s or explicit cert/key/bundle paths, not both", ErrInvalidConfig, EnvPKIDir)
		}
		cfg, err := ResolvePKIDirConfig(pkiDir, trustDomain)
		if err != nil {
			return AuthorityConfig{}, true, err
		}
		cfg.ForbiddenPublicKey = forbiddenPubKey
		return cfg, true, nil
	}
	if certPath == "" || keyPath == "" || bundlePath == "" {
		return AuthorityConfig{}, true, fmt.Errorf("%w: partial PKI env config; %s, %s, and %s must all be set", ErrInvalidConfig, EnvIssuingCert, EnvIssuingKey, EnvClientCABundle)
	}
	return AuthorityConfig{
		TrustDomain:        trustDomain,
		IssuingCertPath:    certPath,
		IssuingKeyPath:     keyPath,
		ClientCABundlePath: bundlePath,
		ForbiddenPublicKey: forbiddenPubKey,
	}, true, nil
}

var (
	defaultServiceMu sync.RWMutex
	defaultService   *Service
)

// DefaultService returns the Hub's PKI Service (which is non-nil with
// `Enabled()==false` when PKI is unconfigured).
func DefaultService() *Service {
	defaultServiceMu.RLock()
	defer defaultServiceMu.RUnlock()
	return defaultService
}

func setDefaultService(svc *Service) {
	defaultServiceMu.Lock()
	defaultService = svc
	defaultServiceMu.Unlock()
}

// ClientTrustRootsPEM exports only public client-identity trust anchors. They
// are never a replacement for the independent HTTPS ServerAuth trust pool.
func (a *IssuingAuthority) ClientTrustRootsPEM() []byte {
	var out []byte
	for _, cert := range a.rootCertificates {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: cert.Raw})...)
	}
	return out
}
