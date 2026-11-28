package pki

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	validTrustDomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,126}[a-z0-9])?$`)
	validNodeUUIDRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{2,63}$`)

	// X.509 SubjectAltName OID (2.5.29.17) — the ONLY extension OID tolerated
	// in an incoming node CSR (and even then strictly cross-checked against the
	// server-assigned identity and never copied verbatim into the issued cert).
	oidExtensionSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}
)

// ValidatedCSR represents a cryptographically verified Ed25519 node CSR whose
// extensions and asserted identity (if any) passed all server-side policy checks.
type ValidatedCSR struct {
	PublicKey            ed25519.PublicKey
	PublicKeyFingerprint string
}

// ValidateTrustDomain checks that a PierOps PKI trust domain is a clean,
// canonical DNS-style identifier (default `pierops.internal`).
func ValidateTrustDomain(domain string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		d = DefaultTrustDomain
	}
	if !validTrustDomainRe.MatchString(d) || strings.Contains(d, "..") {
		return "", fmt.Errorf("%w: invalid trust domain %q", ErrInvalidNodeIdentity, domain)
	}
	return d, nil
}

// ValidateNodeUUID enforces an immutable, path-safe node UUID identifier.
func ValidateNodeUUID(nodeUUID string) (string, error) {
	id := strings.TrimSpace(nodeUUID)
	if !validNodeUUIDRe.MatchString(id) {
		return "", fmt.Errorf("%w: invalid node UUID %q", ErrInvalidNodeIdentity, nodeUUID)
	}
	return id, nil
}

// BuildNodeSPIFFEURI constructs the canonical PierOps node identity URI SAN:
// `spiffe://<trust_domain>/node/<node_uuid>`.
func BuildNodeSPIFFEURI(trustDomain, nodeUUID string) (*url.URL, error) {
	td, err := ValidateTrustDomain(trustDomain)
	if err != nil {
		return nil, err
	}
	id, err := ValidateNodeUUID(nodeUUID)
	if err != nil {
		return nil, err
	}
	return &url.URL{
		Scheme: "spiffe",
		Host:   td,
		Path:   "/node/" + id,
	}, nil
}

// ParseNodeSPIFFEURI extracts and validates `(trustDomain, nodeUUID)` from a
// leaf certificate URI SAN, rejecting extra path segments, queries, or fragments.
func ParseNodeSPIFFEURI(u *url.URL, expectedTrustDomain string) (trustDomain string, nodeUUID string, err error) {
	if u == nil {
		return "", "", fmt.Errorf("%w: missing URI SAN", ErrInvalidClientCert)
	}
	if u.Scheme != "spiffe" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", fmt.Errorf("%w: malformed SPIFFE URI SAN %q", ErrInvalidClientCert, u.String())
	}
	td, err := ValidateTrustDomain(u.Host)
	if err != nil || u.Host != td {
		return "", "", fmt.Errorf("%w: invalid trust domain in URI SAN %q", ErrInvalidClientCert, u.String())
	}
	if expectedTrustDomain != "" {
		wantTD, tdErr := ValidateTrustDomain(expectedTrustDomain)
		if tdErr != nil || td != wantTD {
			return "", "", fmt.Errorf("%w: URI SAN trust domain %q does not match expected %q", ErrInvalidClientCert, td, wantTD)
		}
	}
	if !strings.HasPrefix(u.Path, "/node/") {
		return "", "", fmt.Errorf("%w: URI SAN path %q must start with /node/", ErrInvalidClientCert, u.Path)
	}
	rawNode := strings.TrimPrefix(u.Path, "/node/")
	if strings.Contains(rawNode, "/") {
		return "", "", fmt.Errorf("%w: URI SAN path %q contains extra segments", ErrInvalidClientCert, u.Path)
	}
	nodeID, err := ValidateNodeUUID(rawNode)
	if err != nil {
		return "", "", fmt.Errorf("%w: invalid node UUID in URI SAN: %v", ErrInvalidClientCert, err)
	}
	return td, nodeID, nil
}

// GenerateNodeCSR creates an Agent-local Ed25519 private key (in memory for the
// caller to persist locally with 0600 permissions) and a minimal PKCS#10 CSR.
// Hub NEVER calls this to mint keys on behalf of production nodes.
func GenerateNodeCSR(nodeUUID, trustDomain string) (privKeyPEM []byte, csrPEM []byte, err error) {
	uri, err := BuildNodeSPIFFEURI(trustDomain, nodeUUID)
	if err != nil {
		return nil, nil, err
	}
	id, _ := ValidateNodeUUID(nodeUUID)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate node Ed25519 key: %w", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: id},
		URIs:    []*url.URL{uri},
	}, priv)
	if err != nil {
		return nil, nil, fmt.Errorf("create node CSR: %w", err)
	}
	keyPEM, err := MarshalEd25519PrivateKeyPEM(priv)
	if err != nil {
		return nil, nil, err
	}
	return keyPEM, pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: csrDER}), nil
}

// ValidateNodeCSR performs strict structural, cryptographic, extension, and
// anti-spoofing checks on a PEM-encoded CSR against the server-determined
// `(expectedTrustDomain, expectedNodeUUID)` identity context.
func ValidateNodeCSR(csrPEM []byte, expectedTrustDomain, expectedNodeUUID string) (*ValidatedCSR, error) {
	expectedURI, err := BuildNodeSPIFFEURI(expectedTrustDomain, expectedNodeUUID)
	if err != nil {
		return nil, err
	}
	nodeID, _ := ValidateNodeUUID(expectedNodeUUID)

	csr, pub, err := parseAndCheckEd25519CSR(csrPEM)
	if err != nil {
		return nil, err
	}

	// Reject any attempt to smuggle Subject CN belonging to a different node.
	if cn := strings.TrimSpace(csr.Subject.CommonName); cn != "" && cn != nodeID {
		return nil, fmt.Errorf("%w: CSR CommonName %q conflicts with authorized node %q", ErrCSRIdentityMismatch, cn, nodeID)
	}

	// Reject all extensions except non-critical SubjectAltName (2.5.29.17).
	// Specifically blocks BasicConstraints (IsCA), KeyUsage, ExtKeyUsage,
	// NameConstraints, and any arbitrary custom/critical extensions.
	for _, ext := range csr.Extensions {
		if ext.Critical || !ext.Id.Equal(oidExtensionSubjectAltName) {
			return nil, fmt.Errorf("%w: OID %s (critical=%v)", ErrForbiddenCSRExtension, ext.Id.String(), ext.Critical)
		}
	}

	// Reject DNS, IP, Email SANs and cross-node URI SAN spoofing.
	if len(csr.DNSNames) > 0 || len(csr.IPAddresses) > 0 || len(csr.EmailAddresses) > 0 {
		return nil, fmt.Errorf("%w: DNS/IP/email SANs are prohibited in Agent CSRs", ErrForbiddenCSRSAN)
	}
	if len(csr.URIs) > 1 {
		return nil, fmt.Errorf("%w: at most one SPIFFE URI SAN may appear in CSR", ErrForbiddenCSRSAN)
	}
	if len(csr.URIs) == 1 && csr.URIs[0].String() != expectedURI.String() {
		return nil, fmt.Errorf("%w: CSR URI SAN %q conflicts with authorized %q", ErrCSRIdentityMismatch, csr.URIs[0].String(), expectedURI.String())
	}

	fp, err := PublicKeyFingerprint(pub)
	if err != nil {
		return nil, err
	}
	return &ValidatedCSR{
		PublicKey:            pub,
		PublicKeyFingerprint: fp,
	}, nil
}

func parseAndCheckEd25519CSR(csrPEM []byte) (*x509.CertificateRequest, ed25519.PublicKey, error) {
	if len(csrPEM) == 0 || len(csrPEM) > MaxCSRBytes {
		return nil, nil, ErrOversizedCSR
	}
	block, rest := pem.Decode(csrPEM)
	if block == nil || block.Type != pemTypeCSR || len(block.Headers) > 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return nil, nil, ErrMalformedCSR
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrMalformedCSR, err)
	}
	if csr.PublicKeyAlgorithm != x509.Ed25519 || csr.SignatureAlgorithm != x509.PureEd25519 {
		return nil, nil, ErrUnsupportedAlgorithm
	}
	pub, ok := csr.PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, nil, ErrUnsupportedAlgorithm
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidCSRSignature, err)
	}
	return csr, pub, nil
}
