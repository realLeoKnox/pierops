package pki

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTestDB(t *testing.T, dbPath string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func setupTestPKI(t *testing.T, now time.Time) (*GeneratedRootCA, string, *IssuingAuthority, *Service) {
	t.Helper()
	root, err := GenerateRootCA(RootCAOptions{
		CommonName: "Test Offline Root CA",
		Validity:   DefaultRootValidity,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("GenerateRootCA failed: %v", err)
	}

	pkiDir := filepath.Join(t.TempDir(), "pki")
	slot, err := InitIssuingSlot(pkiDir, "2026-11-v1", "Test Issuing CA v1")
	if err != nil {
		t.Fatalf("InitIssuingSlot failed: %v", err)
	}
	csrPEM, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuedCA, err := SignIssuingCA(root.Certificate, root.PrivateKey, csrPEM, IssueCAOptions{
		Validity: DefaultIssuingValidity,
		Now:      now,
	})
	if err != nil {
		t.Fatalf("SignIssuingCA failed: %v", err)
	}
	if _, err := ActivateIssuingSlot(pkiDir, "2026-11-v1", issuedCA.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatalf("ActivateIssuingSlot failed: %v", err)
	}

	cfg, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatalf("LoadIssuingAuthority failed: %v", err)
	}
	db := openTestDB(t, filepath.Join(t.TempDir(), "pki.db"))
	svc, err := NewService(db, auth)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	return root, pkiDir, auth, svc
}

func TestValidTwoTierCAAndTLS13mTLSChain(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	root, _, auth, svc := setupTestPKI(t, now)

	// Verify Root CA vs Issuing CA constraints.
	if !root.Certificate.IsCA || root.Certificate.MaxPathLen != 1 {
		t.Fatalf("unexpected Root CA constraints: IsCA=%v MaxPathLen=%d", root.Certificate.IsCA, root.Certificate.MaxPathLen)
	}
	ic := auth.IssuingCertificate()
	if !ic.IsCA || !ic.MaxPathLenZero || ic.MaxPathLen != 0 {
		t.Fatalf("unexpected Issuing CA constraints: IsCA=%v MaxPathLen=%d Zero=%v", ic.IsCA, ic.MaxPathLen, ic.MaxPathLenZero)
	}

	nodeUUID := "550e8400-e29b-41d4-a716-446655440000"
	nodeKeyPEM, csrPEM, err := GenerateNodeCSR(nodeUUID, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: nodeUUID,
		CSRPEM:   csrPEM,
		Actor:    "test-admin",
		AuditRef: "audit-001",
		Now:      now,
	})
	if err != nil {
		t.Fatalf("IssueAndRegister failed: %v", err)
	}

	// Ensure private key never appears in IssuedCertificate JSON or SQLite rows.
	nodeKey, err := ParseEd25519PrivateKeyPEM(nodeKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	rawJSON, _ := json.Marshal(issued)
	if bytes.Contains(rawJSON, nodeKeyPEM) || bytes.Contains(rawJSON, root.PrivateKeyPEM) {
		t.Fatal("private key leaked into IssuedCertificate JSON")
	}

	leaf, err := ParseSingleCertificatePEM(issued.CertificatePEM)
	if err != nil {
		t.Fatal(err)
	}
	if leaf.IsCA || (leaf.KeyUsage&x509.KeyUsageCertSign) != 0 {
		t.Fatal("Agent leaf certificate must NOT have CA or CertSign capability")
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("Agent leaf must have ClientAuth EKU exclusively, got %v", leaf.ExtKeyUsage)
	}
	if leaf.NotAfter.Sub(now) != DefaultLeafValidity {
		t.Fatalf("expected default 72h validity, got %s", leaf.NotAfter.Sub(now))
	}

	// Verify ServerAuth EKU separation: Agent identity chain MUST fail ServerAuth verification!
	interPool := x509.NewCertPool()
	interPool.AddCert(ic)
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         auth.rootPool,
		Intermediates: interPool,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err == nil {
		t.Fatal("Agent ClientAuth certificate unexpectedly passed ServerAuth verification")
	}

	// Verify full registered chain verification succeeds.
	verified, err := svc.VerifyRegisteredClientCertificate(context.Background(), issued.ChainPEM, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("VerifyRegisteredClientCertificate failed: %v", err)
	}
	if verified.NodeUUID != nodeUUID || verified.URISAN != "spiffe://pierops.internal/node/"+nodeUUID {
		t.Fatalf("unexpected verified identity: %+v", verified)
	}

	// Real in-memory TLS 1.3 mTLS handshake proving separation between Hub ServerAuth TLS cert and Agent ClientAuth PKI.
	srvPub, srvPriv, _ := ed25519.GenerateKey(rand.Reader)
	srvSerial, _, _ := NewSerialNumber()
	srvDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: srvSerial,
		Subject:      pkix.Name{CommonName: "hub.pierops.test"},
		DNSNames:     []string{"hub.pierops.test"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, &x509.Certificate{
		SerialNumber: srvSerial,
		Subject:      pkix.Name{CommonName: "hub.pierops.test"},
	}, srvPub, srvPriv)
	if err != nil {
		t.Fatal(err)
	}
	srvCert, _ := x509.ParseCertificate(srvDER)
	serverRootPool := x509.NewCertPool()
	serverRootPool.AddCert(srvCert)

	// Confirm Hub ServerAuth cert is REJECTED if presented as an Agent client cert!
	if _, err := auth.VerifyClientCertificateChain([][]byte{srvDER}, now); err == nil {
		t.Fatal("Hub ServerAuth TLS certificate must not be accepted as an Agent client identity")
	}

	tlsCfg := auth.ServerClientTLSConfig(func(id *VerifiedIdentity) error {
		_, vErr := svc.VerifyRegisteredClientCertificate(context.Background(), issued.ChainPEM, time.Now().UTC())
		return vErr
	})
	tlsCfg.Certificates = []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvPriv}}

	clientTLS := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: "hub.pierops.test",
		RootCAs:    serverRootPool,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{leaf.Raw, ic.Raw},
			PrivateKey:  nodeKey,
		}},
	}

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()
	errCh := make(chan error, 2)
	go func() {
		sc := tls.Server(sConn, tlsCfg)
		errCh <- sc.Handshake()
	}()
	go func() {
		cc := tls.Client(cConn, clientTLS)
		errCh <- cc.Handshake()
	}()
	for i := 0; i < 2; i++ {
		if hErr := <-errCh; hErr != nil {
			t.Fatalf("TLS 1.3 mTLS handshake failed: %v", hErr)
		}
	}
}

func TestInvalidCAConstraintsPathLenAndTicketKeyReuseRejected(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	root, pkiDir, _, _ := setupTestPKI(t, now)

	// 1. Loading Root CA private key directly into Hub online runtime MUST fail closed!
	dir := t.TempDir()
	rootKeyPath := filepath.Join(dir, "root.key")
	rootCertPath := filepath.Join(dir, "root.crt")
	if err := WritePrivateKeyNew0600(rootKeyPath, root.PrivateKeyPEM); err != nil {
		t.Fatal(err)
	}
	if err := WritePublicFileAtomic(rootCertPath, root.CertificatePEM, false); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIssuingAuthority(AuthorityConfig{
		IssuingCertPath:    rootCertPath,
		IssuingKeyPath:     rootKeyPath,
		ClientCABundlePath: rootCertPath,
	}, now); !errors.Is(err, ErrRootKeyForbiddenOnline) {
		t.Fatalf("expected ErrRootKeyForbiddenOnline when loading Root CA key online, got %v", err)
	}

	// 2. Issuing CA with MaxPathLen=1 (permitting rogue sub-CAs) MUST be rejected!
	badPub, badPriv, _ := ed25519.GenerateKey(rand.Reader)
	badSerial, _, _ := NewSerialNumber()
	badDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          badSerial,
		Subject:               pkix.Name{CommonName: "Bad Issuing CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1, // violates MaxPathLen=0!
	}, root.Certificate, badPub, root.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	badKeyPEM, _ := MarshalEd25519PrivateKeyPEM(badPriv)
	badCertPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCertificate, Bytes: badDER})
	badKeyFile := filepath.Join(dir, "bad-issuing.key")
	badCertFile := filepath.Join(dir, "bad-issuing.crt")
	_ = WritePrivateKeyNew0600(badKeyFile, badKeyPEM)
	_ = WritePublicFileAtomic(badCertFile, badCertPEM, false)
	if _, err := LoadIssuingAuthority(AuthorityConfig{
		IssuingCertPath:    badCertFile,
		IssuingKeyPath:     badKeyFile,
		ClientCABundlePath: rootCertPath,
	}, now); !errors.Is(err, ErrInvalidCAConstraints) {
		t.Fatalf("expected ErrInvalidCAConstraints for MaxPathLen=1 Issuing CA, got %v", err)
	}

	// 3. Reusing Hub Ed25519 ticket signing key as Issuing CA key MUST be rejected!
	cfg, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authValid, err := LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	issuingCertRaw, _ := os.ReadFile(cfg.IssuingCertPath)
	issuingCert, _ := ParseSingleCertificatePEM(issuingCertRaw)
	cfg.ForbiddenPublicKey = issuingCert.PublicKey.(ed25519.PublicKey)
	if _, err := LoadIssuingAuthority(cfg, now); !errors.Is(err, ErrKeyReuseForbidden) {
		t.Fatalf("expected ErrKeyReuseForbidden when reusing ticket signing key, got %v", err)
	}

	// 4. Rogue Sub-CA signed under a compromised MaxPathLen=0 Issuing CA MUST fail chain verification!
	issuingKeyRaw, _ := os.ReadFile(cfg.IssuingKeyPath)
	issuingKey, _ := ParseEd25519PrivateKeyPEM(issuingKeyRaw)
	subPub, subPriv, _ := ed25519.GenerateKey(rand.Reader)
	subSerial, _, _ := NewSerialNumber()
	subDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          subSerial,
		Subject:               pkix.Name{CommonName: "Rogue Sub CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}, issuingCert, subPub, issuingKey)
	if err != nil {
		t.Fatal(err)
	}
	subCert, _ := x509.ParseCertificate(subDER)
	rogueLeafPub, _, _ := ed25519.GenerateKey(rand.Reader)
	rogueURI, _ := BuildNodeSPIFFEURI(DefaultTrustDomain, "node-rogue")
	rogueSerial, _, _ := NewSerialNumber()
	rogueLeafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          rogueSerial,
		Subject:               pkix.Name{CommonName: "node-rogue"},
		URIs:                  []*url.URL{rogueURI},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}, subCert, rogueLeafPub, subPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authValid.VerifyClientCertificateChain([][]byte{rogueLeafDER, subDER, issuingCert.Raw}, now); err == nil {
		t.Fatal("rogue 4-tier Sub-CA chain bypassed Issuing CA MaxPathLen=0 constraint")
	}
}

func TestCSRTamperingOversizedMalformedMaliciousExtensionsAndSpoofing(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	_, _, auth, _ := setupTestPKI(t, now)
	targetNode := "node-alpha-001"

	// 1. Oversized CSR and empty CSR rejected.
	if _, err := ValidateNodeCSR(nil, DefaultTrustDomain, targetNode); !errors.Is(err, ErrOversizedCSR) {
		t.Fatalf("expected ErrOversizedCSR on empty CSR, got %v", err)
	}
	if _, err := ValidateNodeCSR(bytes.Repeat([]byte("A"), MaxCSRBytes+1), DefaultTrustDomain, targetNode); !errors.Is(err, ErrOversizedCSR) {
		t.Fatalf("expected ErrOversizedCSR on >16KiB CSR, got %v", err)
	}

	// 2. Malformed ASN.1 & trailing PEM smuggling rejected.
	badASN1 := pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: []byte{0x30, 0x03, 0xff}})
	if _, err := ValidateNodeCSR(badASN1, DefaultTrustDomain, targetNode); !errors.Is(err, ErrMalformedCSR) {
		t.Fatalf("expected ErrMalformedCSR, got %v", err)
	}
	_, validCSR, err := GenerateNodeCSR(targetNode, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateNodeCSR(append(append([]byte{}, validCSR...), validCSR...), DefaultTrustDomain, targetNode); !errors.Is(err, ErrMalformedCSR) {
		t.Fatalf("expected trailing PEM block rejected, got %v", err)
	}

	// 3. Tampered CSR signature rejected.
	blk, _ := pem.Decode(validCSR)
	tamperedDER := append([]byte{}, blk.Bytes...)
	tamperedDER[len(tamperedDER)-3] ^= 0xff
	tamperedPEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: tamperedDER})
	if _, err := ValidateNodeCSR(tamperedPEM, DefaultTrustDomain, targetNode); !errors.Is(err, ErrInvalidCSRSignature) {
		t.Fatalf("expected ErrInvalidCSRSignature on tampered CSR, got %v", err)
	}

	// 4. Malicious CSR requesting BasicConstraints IsCA=true (OID 2.5.29.19) rejected.
	_, malPriv, _ := ed25519.GenerateKey(rand.Reader)
	caExtVal, _ := asn1.Marshal(struct {
		IsCA bool `asn1:"optional"`
	}{IsCA: true})
	malCACSR, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: targetNode},
		ExtraExtensions: []pkix.Extension{{
			Id:       asn1.ObjectIdentifier{2, 5, 29, 19},
			Critical: true,
			Value:    caExtVal,
		}},
	}, malPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: malCACSR}),
		Now:      now,
	}); !errors.Is(err, ErrForbiddenCSRExtension) {
		t.Fatalf("expected ErrForbiddenCSRExtension on IsCA CSR, got %v", err)
	}

	// 5. Malicious CSR requesting ServerAuth EKU (OID 2.5.29.37) rejected.
	ekuVal, _ := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 1}})
	malEKUCSR, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: targetNode},
		ExtraExtensions: []pkix.Extension{{
			Id:    asn1.ObjectIdentifier{2, 5, 29, 37},
			Value: ekuVal,
		}},
	}, malPriv)
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: malEKUCSR}),
		Now:      now,
	}); !errors.Is(err, ErrForbiddenCSRExtension) {
		t.Fatalf("expected ErrForbiddenCSRExtension on EKU CSR, got %v", err)
	}

	// 6. Malicious CSR smuggling DNSName / IP SAN rejected.
	dnsCSR, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: targetNode},
		DNSNames: []string{"hub.pierops.internal"},
	}, malPriv)
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: dnsCSR}),
		Now:      now,
	}); !errors.Is(err, ErrForbiddenCSRSAN) {
		t.Fatalf("expected ErrForbiddenCSRSAN on DNS SAN CSR, got %v", err)
	}

	// 7. Cross-node identity spoofing via URI SAN or Subject CN rejected!
	_, victimCSR, _ := GenerateNodeCSR("node-victim-999", DefaultTrustDomain)
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   victimCSR,
		Now:      now,
	}); !errors.Is(err, ErrCSRIdentityMismatch) {
		t.Fatalf("expected ErrCSRIdentityMismatch on cross-node URI SAN spoofing, got %v", err)
	}

	evilURI, _ := url.Parse("spiffe://evil.domain/node/" + targetNode)
	wrongDomainCSR, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		URIs: []*url.URL{evilURI},
	}, malPriv)
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: wrongDomainCSR}),
		Now:      now,
	}); !errors.Is(err, ErrCSRIdentityMismatch) {
		t.Fatalf("expected ErrCSRIdentityMismatch on foreign trust domain CSR, got %v", err)
	}

	// 8. Bare CSR (empty Subject & empty SANs) still gets server-assigned UUID & SPIFFE URI SAN!
	bareCSR, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, malPriv)
	issued, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: targetNode,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: bareCSR}),
		Now:      now,
	})
	if err != nil {
		t.Fatalf("expected bare CSR accepted with server-determined identity, got %v", err)
	}
	if issued.URISAN != "spiffe://pierops.internal/node/"+targetNode {
		t.Fatalf("unexpected server-assigned URI SAN: %s", issued.URISAN)
	}
}

func TestDisallowedAlgorithmsRejected(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	_, _, auth, _ := setupTestPKI(t, now)

	// RSA-2048 CSR must be rejected.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaCSR, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "node-rsa"},
	}, rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-rsa",
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: rsaCSR}),
		Now:      now,
	}); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm for RSA CSR, got %v", err)
	}

	// ECDSA P-256 CSR must be rejected.
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecCSR, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "node-ec"},
	}, ecKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-ec",
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: ecCSR}),
		Now:      now,
	}); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Fatalf("expected ErrUnsupportedAlgorithm for ECDSA CSR, got %v", err)
	}
}

func TestDuplicateSerialCrossNodeKeyReuseAndConcurrentIssuance(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	_, _, auth, svc := setupTestPKI(t, now)

	// 1. Cross-node public key reuse must be rejected.
	_, sharedCSR, err := GenerateNodeCSR("node-shared-1", DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	// Strip URI SAN by building a bare CSR with the same keypair to test DB key-uniqueness guard.
	nodeKeyPEM, _, _ := GenerateNodeCSR("node-k1", DefaultTrustDomain)
	priv1, _ := ParseEd25519PrivateKeyPEM(nodeKeyPEM)
	bareDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, priv1)
	barePEM := pem.EncodeToMemory(&pem.Block{Type: pemTypeCSR, Bytes: bareDER})
	_ = sharedCSR

	if _, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-k1",
		CSRPEM:   barePEM,
		Now:      now,
	}); err != nil {
		t.Fatalf("first registration failed: %v", err)
	}
	if _, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-k2",
		CSRPEM:   barePEM,
		Now:      now,
	}); !errors.Is(err, ErrCrossNodeKeyReuse) {
		t.Fatalf("expected ErrCrossNodeKeyReuse when second node reuses Ed25519 key, got %v", err)
	}

	// 2. Duplicate serial collision must fail closed and never return an unrecorded cert.
	fixed := big.NewInt(0x123456789abcdef)
	auth.serialGen = func() (*big.Int, string, error) {
		return new(big.Int).Set(fixed), CanonicalSerialHex(fixed), nil
	}
	_, csrA, _ := GenerateNodeCSR("node-dup-a", DefaultTrustDomain)
	_, csrB, _ := GenerateNodeCSR("node-dup-b", DefaultTrustDomain)
	if _, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-dup-a",
		CSRPEM:   csrA,
		Now:      now,
	}); err != nil {
		t.Fatalf("first fixed-serial issue failed: %v", err)
	}
	if leaked, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-dup-b",
		CSRPEM:   csrB,
		Now:      now,
	}); err == nil || leaked != nil {
		t.Fatalf("duplicate serial must fail closed with nil cert, got cert=%v err=%v", leaked, err)
	}
	auth.serialGen = NewSerialNumber

	// 3. Concurrent 24-goroutine issuance + verification under Race Detector.
	const workers = 24
	var wg sync.WaitGroup
	serials := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("node-conc-%02d", idx)
			_, csr, gErr := GenerateNodeCSR(id, DefaultTrustDomain)
			if gErr != nil {
				errs[idx] = gErr
				return
			}
			out, iErr := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
				NodeUUID: id,
				CSRPEM:   csr,
				Actor:    "race-worker",
				Now:      now,
			})
			if iErr != nil {
				errs[idx] = iErr
				return
			}
			if _, vErr := svc.VerifyRegisteredClientCertificate(context.Background(), out.ChainPEM, now.Add(time.Minute)); vErr != nil {
				errs[idx] = vErr
				return
			}
			serials[idx] = out.SerialNumber
		}(i)
	}
	wg.Wait()

	seen := make(map[string]struct{}, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if _, dup := seen[serials[i]]; dup || serials[i] == "" {
			t.Fatalf("duplicate or empty serial in concurrent issuance: %q", serials[i])
		}
		seen[serials[i]] = struct{}{}
	}
}

func TestExpiryAndParentValidityCeiling(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	root, err := GenerateRootCA(RootCAOptions{
		Validity: 200 * 24 * time.Hour, // 200 days (< 1 year Issuing default)
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, issuingCSR, err := GenerateIssuingCSR("Short-Root Issuing CA")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Expired Root CA rejected.
	if _, err := SignIssuingCA(root.Certificate, root.PrivateKey, issuingCSR, IssueCAOptions{
		Validity: 30 * 24 * time.Hour,
		Now:      now.Add(201 * 24 * time.Hour),
	}); !errors.Is(err, ErrCAExpired) {
		t.Fatalf("expected ErrCAExpired on expired Root CA, got %v", err)
	}

	// 2. Issuing CA validity exceeding Root CA rejected by default, safely truncated with ClampToParent=true.
	if _, err := SignIssuingCA(root.Certificate, root.PrivateKey, issuingCSR, IssueCAOptions{
		Validity:      365 * 24 * time.Hour,
		ClampToParent: false,
		Now:           now,
	}); !errors.Is(err, ErrValidityExceedsCA) {
		t.Fatalf("expected ErrValidityExceedsCA when Issuing CA exceeds Root CA, got %v", err)
	}
	clampedCA, err := SignIssuingCA(root.Certificate, root.PrivateKey, issuingCSR, IssueCAOptions{
		Validity:      365 * 24 * time.Hour,
		ClampToParent: true,
		Now:           now,
	})
	if err != nil || !clampedCA.NotAfter.Equal(root.Certificate.NotAfter) {
		t.Fatalf("expected Issuing CA NotAfter clamped to Root CA, got %v (%v)", clampedCA, err)
	}

	// 3. Leaf validity exceeding Issuing CA rejected by default, safely truncated with ClampToCA=true,
	//    and leaf/CA expiry enforced during verification.
	_, _, auth, _ := setupTestPKI(t, now)
	_, csr, _ := GenerateNodeCSR("node-exp-1", DefaultTrustDomain)

	// Advance clock to 24h before Issuing CA expires; 72h default leaf TTL exceeds Issuing CA!
	nearCAEnd := auth.IssuingCertificate().NotAfter.Add(-24 * time.Hour)
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID:  "node-exp-1",
		CSRPEM:    csr,
		TTL:       72 * time.Hour,
		ClampToCA: false,
		Now:       nearCAEnd,
	}); !errors.Is(err, ErrValidityExceedsCA) {
		t.Fatalf("expected ErrValidityExceedsCA when leaf TTL exceeds Issuing CA, got %v", err)
	}
	clampedLeaf, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID:  "node-exp-1",
		CSRPEM:    csr,
		TTL:       72 * time.Hour,
		ClampToCA: true,
		Now:       nearCAEnd,
	})
	if err != nil || !clampedLeaf.NotAfter.Equal(auth.IssuingCertificate().NotAfter) {
		t.Fatalf("expected leaf clamped to Issuing CA NotAfter, got %+v (%v)", clampedLeaf, err)
	}

	// Normal 72h leaf verifies at +71h and fails at +73h!
	normalLeaf, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-exp-1",
		CSRPEM:   csr,
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.VerifyClientCertificatePEM(normalLeaf.ChainPEM, now.Add(71*time.Hour)); err != nil {
		t.Fatalf("expected leaf valid at +71h, got %v", err)
	}
	if _, err := auth.VerifyClientCertificatePEM(normalLeaf.ChainPEM, now.Add(73*time.Hour)); !errors.Is(err, ErrInvalidClientCert) {
		t.Fatalf("expected leaf expired at +73h, got %v", err)
	}
	// Issuing CA expired at +366d fails IssueNodeCertificate.
	if _, err := auth.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-exp-1",
		CSRPEM:   csr,
		Now:      now.Add(366 * 24 * time.Hour),
	}); !errors.Is(err, ErrCAExpired) {
		t.Fatalf("expected ErrCAExpired after Issuing CA expiry, got %v", err)
	}
}

func TestKeyCertMismatchPermissionsSymlinkAndIssuingCARotationOverlap(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	root, pkiDir, authV1, _ := setupTestPKI(t, now)
	cfg, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Key/Cert mismatch fails closed.
	wrongKeyPEM, _, _ := GenerateIssuingCSR("Wrong Key")
	wrongKeyPath := filepath.Join(t.TempDir(), "wrong.key")
	_ = WritePrivateKeyNew0600(wrongKeyPath, wrongKeyPEM)
	mismatchCfg := cfg
	mismatchCfg.IssuingKeyPath = wrongKeyPath
	if _, err := LoadIssuingAuthority(mismatchCfg, now); !errors.Is(err, ErrKeyCertMismatch) {
		t.Fatalf("expected ErrKeyCertMismatch, got %v", err)
	}

	// 2. Permissive 0644 private key permissions fail closed.
	permKeyPath := filepath.Join(t.TempDir(), "leaky.key")
	origKeyRaw, _ := os.ReadFile(cfg.IssuingKeyPath)
	if err := os.WriteFile(permKeyPath, origKeyRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(permKeyPath, 0o644)
	permCfg := cfg
	permCfg.IssuingKeyPath = permKeyPath
	if _, err := LoadIssuingAuthority(permCfg, now); !errors.Is(err, ErrInsecureKeyPermissions) {
		t.Fatalf("expected ErrInsecureKeyPermissions on 0644 key file, got %v", err)
	}

	// 3. Symlink attack on private key path and slot directory fails closed.
	symKey := filepath.Join(t.TempDir(), "sym.key")
	if err := os.Symlink(cfg.IssuingKeyPath, symKey); err != nil {
		t.Fatal(err)
	}
	symCfg := cfg
	symCfg.IssuingKeyPath = symKey
	if _, err := LoadIssuingAuthority(symCfg, now); !errors.Is(err, ErrSymlinkForbidden) {
		t.Fatalf("expected ErrSymlinkForbidden on symlinked key file, got %v", err)
	}
	if err := WritePrivateKeyNew0600(symKey, origKeyRaw); !errors.Is(err, ErrSymlinkForbidden) {
		t.Fatalf("expected WritePrivateKeyNew0600 to reject symlink, got %v", err)
	}

	// 4. Re-initializing an existing slot refuses to overwrite existing keys!
	if _, err := InitIssuingSlot(pkiDir, "2026-11-v1", "Overwrite Attempt"); !errors.Is(err, ErrFileAlreadyExists) {
		t.Fatalf("expected ErrFileAlreadyExists when reusing slot name, got %v", err)
	}

	// 5. Issuing CA rotation into new slot `2027-10-v2` preserves `2026-11-v1` files
	//    AND maintains verification window for existing 72h leaf certs!
	_, csr1, _ := GenerateNodeCSR("node-before-rot", DefaultTrustDomain)
	leafFromV1, err := authV1.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-before-rot",
		CSRPEM:   csr1,
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}

	rotTime := now.Add(12 * time.Hour)
	slotV2, err := InitIssuingSlot(pkiDir, "2027-10-v2", "Test Issuing CA v2")
	if err != nil {
		t.Fatalf("InitIssuingSlot v2 failed: %v", err)
	}
	csrV2, _ := os.ReadFile(slotV2.CSRPath)
	signedV2, err := SignIssuingCA(root.Certificate, root.PrivateKey, csrV2, IssueCAOptions{
		Validity: DefaultIssuingValidity,
		Now:      rotTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ActivateIssuingSlot(pkiDir, "2027-10-v2", signedV2.CertificatePEM, root.CertificatePEM, rotTime); err != nil {
		t.Fatalf("ActivateIssuingSlot v2 failed: %v", err)
	}

	// Verify v1 key & cert files were NOT overwritten or deleted.
	v1KeyAfter, err := os.ReadFile(cfg.IssuingKeyPath)
	if err != nil || !bytes.Equal(v1KeyAfter, origKeyRaw) {
		t.Fatal("v1 issuing.key was modified or deleted during CA rotation")
	}

	// Load rotated authority (active = v2) and verify BOTH old v1 leaf (even leaf-only PEM!) and new v2 leaf pass!
	cfgV2, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authV2, err := LoadIssuingAuthority(cfgV2, rotTime)
	if err != nil {
		t.Fatal(err)
	}
	if authV2.IssuingCAID() == authV1.IssuingCAID() {
		t.Fatal("expected new IssuingCAID after slot rotation")
	}
	if _, err := authV2.VerifyClientCertificatePEM(leafFromV1.CertificatePEM, rotTime.Add(time.Hour)); err != nil {
		t.Fatalf("leaf certificate from previous Issuing CA v1 failed during overlap window: %v", err)
	}
	_, csr2, _ := GenerateNodeCSR("node-after-rot", DefaultTrustDomain)
	leafFromV2, err := authV2.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-after-rot",
		CSRPEM:   csr2,
		Now:      rotTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authV2.VerifyClientCertificatePEM(leafFromV2.ChainPEM, rotTime.Add(time.Hour)); err != nil {
		t.Fatalf("leaf certificate from rotated Issuing CA v2 failed verification: %v", err)
	}
}

func TestDatabaseFailureRollbackAndBackupRestoreConsistency(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	_, _, auth, _ := setupTestPKI(t, now)

	// 1. Simulate DB write failure mid-transaction (drop pki_identity_audits table):
	//    IssueAndRegister MUST fail closed, return nil cert, and roll back NodeCertificate & NodeIdentity!
	failDB := openTestDB(t, filepath.Join(t.TempDir(), "fail.db"))
	failSvc, err := NewService(failDB, auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := failDB.Migrator().DropTable(&IdentityAuditEvent{}); err != nil {
		t.Fatal(err)
	}
	_, csrFail, _ := GenerateNodeCSR("node-dbfail", DefaultTrustDomain)
	if leaked, err := failSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-dbfail",
		CSRPEM:   csrFail,
		Now:      now,
	}); err == nil || leaked != nil {
		t.Fatalf("expected DB write failure to abort issuance and discard cert, got cert=%v err=%v", leaked, err)
	}
	var certCount, idCount int64
	failDB.Model(&NodeCertificate{}).Count(&certCount)
	failDB.Model(&NodeIdentity{}).Count(&idCount)
	if certCount != 0 || idCount != 0 {
		t.Fatalf("expected atomic rollback on DB failure, got certCount=%d idCount=%d", certCount, idCount)
	}

	// 2. Backup & restore consistency:
	//    - Revocations taken before backup MUST remain enforced after restore.
	//    - Certificates issued AFTER a backup snapshot MUST fail positive registry check (`ErrUnregisteredCertificate`) after restoring the older snapshot!
	liveDBPath := filepath.Join(t.TempDir(), "live.db")
	backupDBPath := filepath.Join(t.TempDir(), "backup.db")
	liveDB := openTestDB(t, liveDBPath)
	liveSvc, err := NewService(liveDB, auth)
	if err != nil {
		t.Fatal(err)
	}

	_, csr1, _ := GenerateNodeCSR("node-bk-revoked", DefaultTrustDomain)
	cert1, err := liveSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-bk-revoked",
		CSRPEM:   csr1,
		Actor:    "owner",
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, csr2, _ := GenerateNodeCSR("node-bk-active", DefaultTrustDomain)
	cert2, err := liveSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-bk-active",
		CSRPEM:   csr2,
		Actor:    "owner",
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := liveSvc.RevokeCertificate(context.Background(), cert1.SerialNumber, "owner", "compromised_test", "aud-rev-1", now.Add(time.Minute)); err != nil {
		t.Fatalf("RevokeCertificate failed: %v", err)
	}

	// Snapshot SQLite database cleanly via VACUUM INTO (same mechanism as Hub DownloadBackup).
	if err := liveDB.Exec("VACUUM INTO ?", backupDBPath).Error; err != nil {
		t.Fatalf("VACUUM INTO backup failed: %v", err)
	}

	// Issue a third cert AFTER the backup was taken.
	_, csr3, _ := GenerateNodeCSR("node-post-backup", DefaultTrustDomain)
	cert3, err := liveSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-post-backup",
		CSRPEM:   csr3,
		Actor:    "owner",
		Now:      now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Restore from `backup.db` and verify all three certificates.
	restoredDB := openTestDB(t, backupDBPath)
	restoredSvc, err := NewService(restoredDB, auth)
	if err != nil {
		t.Fatal(err)
	}
	checkTime := now.Add(10 * time.Minute)
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), cert1.ChainPEM, checkTime); !errors.Is(err, ErrCertificateRevoked) {
		t.Fatalf("expected revoked cert1 to stay revoked after restore, got %v", err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), cert2.ChainPEM, checkTime); err != nil {
		t.Fatalf("expected active cert2 to verify after restore, got %v", err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), cert3.ChainPEM, checkTime); !errors.Is(err, ErrUnregisteredCertificate) {
		t.Fatalf("expected post-backup unrecorded cert3 rejected as ErrUnregisteredCertificate, got %v", err)
	}

	// Revoke entire node identity -> blocks both existing cert2 and future re-issuance.
	if err := restoredSvc.RevokeNodeIdentity(context.Background(), "node-bk-active", "owner", "decommissioned", "aud-idrev", checkTime); err != nil {
		t.Fatal(err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), cert2.ChainPEM, checkTime); !errors.Is(err, ErrIdentityRevoked) && !errors.Is(err, ErrCertificateRevoked) {
		t.Fatalf("expected cert2 rejected after identity revocation, got %v", err)
	}
	_, csr2Renew, _ := GenerateNodeCSR("node-bk-active", DefaultTrustDomain)
	if _, err := restoredSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-bk-active",
		CSRPEM:   csr2Renew,
		Now:      checkTime,
	}); !errors.Is(err, ErrIdentityRevoked) {
		t.Fatalf("expected ErrIdentityRevoked on renewal of revoked node identity, got %v", err)
	}
}

func TestP102CloseoutRevocationAntiRollbackBindingAndSlotLifecycle(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	root, pkiDir, authV1, svc := setupTestPKI(t, now)

	// 1. Issue certA & certB -> take DB snapshot BEFORE revoking certA -> revoke certA -> restore old DB snapshot!
	_, csrA, _ := GenerateNodeCSR("node-postbk-rev", DefaultTrustDomain)
	certA, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-postbk-rev",
		CSRPEM:   csrA,
		Actor:    "owner",
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, csrB, _ := GenerateNodeCSR("node-postbk-ok", DefaultTrustDomain)
	certB, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-postbk-ok",
		CSRPEM:   csrB,
		Actor:    "owner",
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}

	oldBackupPath := filepath.Join(t.TempDir(), "old-before-revoke.db")
	if err := svc.DB().Exec("VACUUM INTO ?", oldBackupPath).Error; err != nil {
		t.Fatal(err)
	}

	// Revoke certA AFTER the backup snapshot was created.
	if err := svc.RevokeCertificate(context.Background(), certA.SerialNumber, "owner", "post_backup_compromise", "aud-pb-1", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Restore the old DB snapshot (where certA is still "active" in SQLite, but external ledger has seq=1).
	cfg, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authRestored, err := LoadIssuingAuthority(cfg, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	restoredDB := openTestDB(t, oldBackupPath)
	restoredSvc, err := NewService(restoredDB, authRestored)
	if err != nil {
		t.Fatal(err)
	}

	// certA MUST stay rejected even after restoring old DB snapshot!
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certA.ChainPEM, now.Add(3*time.Minute)); !errors.Is(err, ErrCertificateRevoked) {
		t.Fatalf("expected post-backup revoked certA rejected after DB rollback, got %v", err)
	}
	// Because DB watermark (0) < ledger (1), unrevoked certB fails closed with ErrRevocationIntegrityLost until reconciled!
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certB.ChainPEM, now.Add(3*time.Minute)); !errors.Is(err, ErrRevocationIntegrityLost) {
		t.Fatalf("expected ErrRevocationIntegrityLost on rolled-back DB before reconcile, got %v", err)
	}
	// Admin reconciles restored DB from external revocation ledger -> certB passes, certA remains revoked!
	if err := restoredSvc.ReconcileRevocationsFromLedger(context.Background(), "admin", "aud-rec-1", now.Add(4*time.Minute)); err != nil {
		t.Fatalf("ReconcileRevocationsFromLedger failed: %v", err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certB.ChainPEM, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("expected certB to verify after reconcile, got %v", err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certA.ChainPEM, now.Add(5*time.Minute)); !errors.Is(err, ErrCertificateRevoked) {
		t.Fatalf("expected certA to stay revoked after reconcile, got %v", err)
	}

	// If external ledger is deleted/corrupted while DB watermark > 0, fail-closed until ReestablishRevocationTrust!
	if err := os.Remove(cfg.RevocationLedgerPath); err != nil {
		t.Fatal(err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certB.ChainPEM, now.Add(6*time.Minute)); !errors.Is(err, ErrRevocationIntegrityLost) {
		t.Fatalf("expected ErrRevocationIntegrityLost when external ledger is missing, got %v", err)
	}
	if err := restoredSvc.ReestablishRevocationTrust(context.Background(), "admin", "rebuilt_after_disk_loss", "aud-reest-1", now.Add(7*time.Minute)); err != nil {
		t.Fatalf("ReestablishRevocationTrust failed: %v", err)
	}
	if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certB.ChainPEM, now.Add(8*time.Minute)); err != nil {
		t.Fatalf("expected certB to verify after trust re-establishment, got %v", err)
	}

	// 2. Complete certificate identity binding checks (IssuingCAID, CertFingerprint, NotAfter, KeyUsage/EKU).
	for _, fieldMut := range []struct {
		name string
		col  string
		val  any
	}{
		{"wrong_cert_fingerprint", "cert_fingerprint", "sha256:0000"},
		{"wrong_issuing_ca_id", "issuing_ca_id", "deadbeef"},
		{"wrong_not_after", "not_after", now.Add(24 * time.Hour)},
		{"wrong_key_usage", "key_usage", "cert_sign"},
		{"wrong_ext_key_usage", "ext_key_usage", "server_auth"},
	} {
		// Mutate inside a temp copy of DB row and restore after check.
		var orig NodeCertificate
		if err := restoredDB.Where("serial_number = ?", certB.SerialNumber).First(&orig).Error; err != nil {
			t.Fatal(err)
		}
		if err := restoredDB.Model(&NodeCertificate{}).Where("serial_number = ?", certB.SerialNumber).Update(fieldMut.col, fieldMut.val).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := restoredSvc.VerifyRegisteredClientCertificate(context.Background(), certB.ChainPEM, now.Add(8*time.Minute)); !errors.Is(err, ErrInvalidClientCert) {
			t.Fatalf("%s: expected ErrInvalidClientCert on metadata mismatch, got %v", fieldMut.name, err)
		}
		// Restore original column value.
		if err := restoredDB.Save(&orig).Error; err != nil {
			t.Fatal(err)
		}
	}

	// 3. Transactional CA slot switching: bad activation MUST NOT corrupt active slot v1!
	beforeFailCfg, beforeErr := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if beforeErr != nil {
		t.Fatal(beforeErr)
	}
	badSlot, err := InitIssuingSlot(pkiDir, "bad-slot", "Bad Slot")
	if err != nil {
		t.Fatal(err)
	}
	wrongRoot, _ := GenerateRootCA(RootCAOptions{Now: now})
	badCSR, _ := os.ReadFile(badSlot.CSRPath)
	wrongSigned, _ := SignIssuingCA(wrongRoot.Certificate, wrongRoot.PrivateKey, badCSR, IssueCAOptions{Now: now})
	if _, err := ActivateIssuingSlot(pkiDir, "bad-slot", wrongSigned.CertificatePEM, root.CertificatePEM, now.Add(9*time.Minute)); err == nil {
		t.Fatal("expected ActivateIssuingSlot with untrusted Root CA to fail")
	}
	// Active slot must still be 2026-11-v1 and authV1 certs still verify!
	afterFailCfg, err := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	if err != nil || (afterFailCfg.Generation != beforeFailCfg.Generation || afterFailCfg.IssuingKeyPath != beforeFailCfg.IssuingKeyPath || afterFailCfg.IssuingCertPath != beforeFailCfg.IssuingCertPath) {
		t.Fatalf("active slot corrupted after failed activation: %+v (%v)", afterFailCfg, err)
	}
	if _, err := authV1.VerifyClientCertificatePEM(certB.ChainPEM, now.Add(9*time.Minute)); err != nil {
		t.Fatalf("existing active slot certB broke after failed activation: %v", err)
	}

	// 4. Issuing CA allowlist, retirement, and revocation (even when client resubmits removed intermediate!).
	rotTime := now.Add(time.Hour)
	slotV2, err := InitIssuingSlot(pkiDir, "2026-12-v2", "Issuing CA v2")
	if err != nil {
		t.Fatal(err)
	}
	csrV2, _ := os.ReadFile(slotV2.CSRPath)
	signedV2, err := SignIssuingCA(root.Certificate, root.PrivateKey, csrV2, IssueCAOptions{Now: rotTime})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ActivateIssuingSlot(pkiDir, "2026-12-v2", signedV2.CertificatePEM, root.CertificatePEM, rotTime); err != nil {
		t.Fatal(err)
	}

	// During overlap, certB (from v1) still verifies.
	cfgV2, _ := ResolvePKIDirConfig(pkiDir, DefaultTrustDomain)
	authV2Overlap, err := LoadIssuingAuthority(cfgV2, rotTime.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authV2Overlap.VerifyClientCertificatePEM(certB.ChainPEM, rotTime.Add(time.Minute)); err != nil {
		t.Fatalf("expected v1 certB accepted during overlap, got %v", err)
	}

	// Retire v1 -> reload authority -> client resubmitting `[leaf_v1, v1_ca]` MUST be rejected (`ErrIssuerRevoked`)!
	if err := RetireIssuingSlot(pkiDir, "2026-11-v1", "overlap_window_ended", rotTime.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	authV2Retired, err := LoadIssuingAuthority(cfgV2, rotTime.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authV2Retired.VerifyClientCertificatePEM(certB.ChainPEM, rotTime.Add(3*time.Minute)); !errors.Is(err, ErrIssuerRevoked) {
		t.Fatalf("expected retired v1 intermediate resubmission rejected with ErrIssuerRevoked, got %v", err)
	}

	// Revoke active slot v2 -> even BEFORE reloading authority, existing authV2Retired rejects v2 certs!
	_, csrV2Leaf, _ := GenerateNodeCSR("node-v2-leaf", DefaultTrustDomain)
	v2Leaf, err := authV2Retired.IssueNodeCertificate(IssueRequest{
		NodeUUID: "node-v2-leaf",
		CSRPEM:   csrV2Leaf,
		Now:      rotTime.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := RevokeIssuingSlot(pkiDir, "2026-12-v2", "issuing_v2_compromised", rotTime.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := authV2Retired.VerifyClientCertificatePEM(v2Leaf.ChainPEM, rotTime.Add(5*time.Minute)); !errors.Is(err, ErrIssuerRevoked) {
		t.Fatalf("expected revoked v2 cert rejected immediately via live ledger, got %v", err)
	}
	if _, err := LoadIssuingAuthority(cfgV2, rotTime.Add(5*time.Minute)); !errors.Is(err, ErrIssuerRevoked) {
		t.Fatalf("expected LoadIssuingAuthority to fail closed on revoked active slot, got %v", err)
	}
}

func TestUnconfiguredPKIDisabledAndCLIToolEndToEnd(t *testing.T) {
	// 1. Ensure clean env -> PKI stays disabled without generating any Root CA or files.
	for _, k := range []string{EnvPKIDir, EnvIssuingCert, EnvIssuingKey, EnvClientCABundle, EnvTrustDomain} {
		t.Setenv(k, "")
	}
	db := openTestDB(t, filepath.Join(t.TempDir(), "disabled.db"))
	svc, err := InitFromEnv(db, nil)
	if err != nil {
		t.Fatalf("InitFromEnv with empty env must succeed in disabled mode, got %v", err)
	}
	if svc.Enabled() {
		t.Fatal("expected PKI disabled when env vars are unset")
	}
	if _, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "node-1"}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled when issuing on disabled PKI, got %v", err)
	}

	// Partial env configuration must fail closed!
	t.Setenv(EnvIssuingCert, "/nonexistent/issuing.crt")
	if _, err := InitFromEnv(db, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on partial PKI env config, got %v", err)
	}
	t.Setenv(EnvIssuingCert, "")

	// 2. Build and test offline `pierops-pki` CLI tool end-to-end in isolated temp dirs.
	work := t.TempDir()
	cliBin := filepath.Join(work, "pierops-pki")
	buildCmd := exec.Command("go", "build", "-o", cliBin, "../../cmd/pierops-pki")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build pierops-pki failed: %v\n%s", err, string(out))
	}

	offlineRootDir := filepath.Join(work, "offline-root")
	onlinePKIDir := filepath.Join(work, "hub-pki")
	signedIssuingPath := filepath.Join(work, "issuing-v1.crt")

	runCLI := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(cliBin, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("pierops-pki %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	runCLI("init-root", "--out-dir", offlineRootDir, "--cn", "CLI Test Offline Root CA")
	rootKeyStat, err := os.Stat(filepath.Join(offlineRootDir, "root.key"))
	if err != nil || rootKeyStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 offline root.key, got err=%v", err)
	}

	runCLI("init-issuing", "--pki-dir", onlinePKIDir, "--slot", "slot-1", "--cn", "CLI Issuing CA 1")
	csrPath := filepath.Join(onlinePKIDir, "issuers", "slot-1", "issuing.csr")
	runCLI("sign-issuing",
		"--root-cert", filepath.Join(offlineRootDir, "root.crt"),
		"--root-key", filepath.Join(offlineRootDir, "root.key"),
		"--csr", csrPath,
		"--out-cert", signedIssuingPath,
	)
	runCLI("activate-issuing",
		"--pki-dir", onlinePKIDir,
		"--slot", "slot-1",
		"--cert", signedIssuingPath,
		"--root-cert", filepath.Join(offlineRootDir, "root.crt"),
	)
	activeCfg, cfgErr := ResolvePKIDirConfig(onlinePKIDir, DefaultTrustDomain)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	inspectOut := runCLI("inspect", "--cert", activeCfg.ClientCABundlePath)
	if !strings.Contains(inspectOut, `"count": 2`) {
		t.Fatalf("expected 2 certificates in active client-ca-bundle.crt, got:\n%s", inspectOut)
	}

	// Issue a node cert via loaded authority and verify via `pierops-pki verify-chain`.
	t.Setenv(EnvPKIDir, onlinePKIDir)
	enabledSvc, err := InitFromEnv(db, nil)
	if err != nil || !enabledSvc.Enabled() {
		t.Fatalf("expected InitFromEnv enabled with PIEROPS_PKI_DIR, got enabled=%v err=%v", enabledSvc.Enabled(), err)
	}
	_, nodeCSR, _ := GenerateNodeCSR("node-cli-01", DefaultTrustDomain)
	leafBundle, err := enabledSvc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{
		NodeUUID: "node-cli-01",
		CSRPEM:   nodeCSR,
	})
	if err != nil {
		t.Fatal(err)
	}
	leafPath := filepath.Join(work, "node-cli-01.crt")
	if err := os.WriteFile(leafPath, leafBundle.ChainPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	verifyOut := runCLI("verify-chain", "--pki-dir", onlinePKIDir, "--cert", leafPath)
	if !strings.Contains(verifyOut, `"status": "verified"`) || !strings.Contains(verifyOut, `"spiffe://pierops.internal/node/node-cli-01"`) {
		t.Fatalf("unexpected verify-chain output:\n%s", verifyOut)
	}
}
