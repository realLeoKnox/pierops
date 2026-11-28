// Package enrollment implements the P10.3 Agent-side minimal HTTPS enrollment
// client. It runs strictly within the independent Agent Go module without
// importing Hub private packages, generates the Agent's Ed25519 TLS private
// key locally (0600, never transmitted), verifies the Hub HTTPS server
// certificate (no InsecureSkipVerify), validates returned leaf certificates
// against the local key and expected node UUID, and supports breakpoint recovery
// when a redeem response is lost.
package enrollment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"strconv"
	"strings"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

const (
	recoverySignDomain = "pierops-enroll-recover-v1\x00"
	maxResponseBytes   = 256 * 1024
)

// Options configures one Agent enrollment or breakpoint recovery attempt.
type Options struct {
	Endpoint string
	Token    string // passed in memory from stdin/prompt; never persisted or logged
	StateDir string
	CACert   string // optional PEM path for private Hub HTTPS server CA
	Now      func() time.Time
}

// PersistedIdentity stores non-secret node identity metadata alongside
// the private key and certificate chain in one immutable identity generation.
type PersistedIdentity struct {
	NodeUUID     string    `json:"node_uuid"`
	TrustDomain  string    `json:"trust_domain"`
	NodeName     string    `json:"node_name"`
	SerialNumber string    `json:"serial_number"`
	IssuingCAID  string    `json:"issuing_ca_id"`
	NotBefore    time.Time `json:"not_before"`
	NotAfter     time.Time `json:"not_after"`
	HubPublicKey string    `json:"hub_public_key,omitempty"`
	HubKeyID     string    `json:"hub_key_id,omitempty"`
	EnrolledAt   time.Time `json:"enrolled_at"`
}

type pendingState struct {
	Version          int             `json:"version"`
	Phase            string          `json:"phase"`
	TokenDigest      string          `json:"token_digest"`
	ClientCARootsPEM string          `json:"client_ca_roots_pem"`
	Response         *enrollResponse `json:"response,omitempty"`
	Endpoint         string          `json:"endpoint"`
	RequestID        string          `json:"request_id"`
	GrantID          string          `json:"grant_id"`
	NodeUUID         string          `json:"node_uuid"`
	TrustDomain      string          `json:"trust_domain"`
	CSRPEM           string          `json:"csr_pem"`
}

type apiEnvelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type bootstrapResponse struct {
	ClientCARootsPEM string    `json:"client_ca_roots_pem"`
	GrantID          string    `json:"grant_id"`
	NodeUUID         string    `json:"node_uuid"`
	TrustDomain      string    `json:"trust_domain"`
	NodeName         string    `json:"node_name"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type enrollResponse struct {
	GrantID          string    `json:"grant_id"`
	NodeUUID         string    `json:"node_uuid"`
	TrustDomain      string    `json:"trust_domain"`
	NodeName         string    `json:"node_name"`
	SerialNumber     string    `json:"serial_number"`
	IssuingCAID      string    `json:"issuing_ca_id"`
	NotBefore        time.Time `json:"not_before"`
	NotAfter         time.Time `json:"not_after"`
	RecoveryDeadline time.Time `json:"recovery_deadline"`
	CertificatePEM   string    `json:"certificate_pem"`
	ChainPEM         string    `json:"chain_pem"`
	HubPublicKey     string    `json:"hub_public_key,omitempty"`
	HubKeyID         string    `json:"hub_key_id,omitempty"`
}

type challengeResponse struct {
	ChallengeID string    `json:"challenge_id"`
	GrantID     string    `json:"grant_id"`
	RequestID   string    `json:"request_id"`
	Nonce       string    `json:"nonce"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// Enroll performs verified HTTPS enrollment (or resumes a previously
// interrupted enrollment using `pending_enrollment.json` + local `node.key`)
// and atomically persists the resulting node identity and certificate chain.
func Enroll(ctx context.Context, opts Options) (*PersistedIdentity, error) {
	endpoint, err := validateHTTPSURL(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return nil, errors.New("enrollment token is required (must be provided via stdin or prompt)")
	}
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		return nil, errors.New("state_dir is required")
	}

	store, err := openIdentityStore(stateDir)
	if err != nil {
		return nil, err
	}
	defer store.close()
	if active, e := store.active(); e != nil {
		return nil, e
	} else if active {
		return nil, errors.New("existing node identity is protected; enrollment cannot overwrite it")
	}
	client, err := buildVerifiedHTTPSClient(opts.CACert)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	raw, pErr := store.read("pending_enrollment.json")
	var pending pendingState
	if pErr == nil {
		if err = json.Unmarshal(raw, &pending); err != nil {
			return nil, errors.New("corrupted pending enrollment; preserve state for administrator recovery")
		}
	} else if !errors.Is(pErr, os.ErrNotExist) {
		return nil, pErr
	}
	// A pending request must never silently generate a replacement key.
	if pErr == nil {
		if _, err = store.read("node.key"); err != nil {
			return nil, errors.New("pending enrollment key missing or unsafe; preserve state for administrator recovery")
		}
	}
	key, err := store.key()
	if err != nil {
		return nil, err
	}
	tokenHash := sha256.Sum256([]byte(token))
	tokenDigest := hex.EncodeToString(tokenHash[:])
	save := func() error {
		raw, e := json.Marshal(&pending)
		if e != nil {
			return e
		}
		return store.write("pending_enrollment.json", raw)
	}
	if errors.Is(pErr, os.ErrNotExist) {
		boot, e := callBootstrap(ctx, client, endpoint, token)
		if e != nil {
			return nil, e
		}
		csr, e := createNodeCSRPEM(key, boot.NodeUUID, boot.TrustDomain)
		if e != nil {
			return nil, e
		}
		requestID, e := randomHex(16)
		if e != nil {
			return nil, e
		}
		pending = pendingState{Version: 1, Phase: "prepared", TokenDigest: tokenDigest, Endpoint: endpoint, RequestID: "enr-" + requestID, GrantID: boot.GrantID, NodeUUID: boot.NodeUUID, TrustDomain: boot.TrustDomain, CSRPEM: string(csr), ClientCARootsPEM: boot.ClientCARootsPEM}
		if e = save(); e != nil {
			return nil, e
		}
	}
	if pending.Version != 1 || pending.TokenDigest != tokenDigest || pending.Endpoint != endpoint || pending.GrantID == "" || pending.RequestID == "" || pending.ClientCARootsPEM == "" {
		return nil, errors.New("pending enrollment binding invalid; preserve original grant and state for administrator recovery")
	}
	if err = validatePendingCSR(&pending, key.Public().(ed25519.PublicKey)); err != nil {
		return nil, err
	}
	switch pending.Phase {
	case "prepared", "redeem_unknown", "response_received":
	default:
		return nil, errors.New("unknown pending enrollment phase")
	}
	res := pending.Response
	if res == nil {
		// Persist unknown BEFORE sending. After a crash the exact Redeem is tried
		// again; a still-pending grant succeeds, a consumed grant uses PoP recovery.
		wasUnknown := pending.Phase == "redeem_unknown"
		pending.Phase = "redeem_unknown"
		if err = save(); err != nil {
			return nil, err
		}
		res, err = callRedeem(ctx, client, endpoint, token, pending.RequestID, pending.CSRPEM)
		if err != nil {
			if !wasUnknown {
				return nil, err
			}
			res, err = recoverLostEnrollment(ctx, client, endpoint, token, &pending, key)
			if err != nil {
				return nil, errors.New("enrollment unresolved; retry with the same grant and state before its recovery window ends")
			}
		}
		if err = verifyIssuedCertificate(res, &pending, key.Public().(ed25519.PublicKey), nowFn()); err != nil {
			return nil, err
		}
		pending.Response = res
		pending.Phase = "response_received"
		if err = save(); err != nil {
			return nil, err
		}
	}
	if err = verifyIssuedCertificate(res, &pending, key.Public().(ed25519.PublicKey), nowFn()); err != nil {
		return nil, err
	}
	persisted := &PersistedIdentity{NodeUUID: res.NodeUUID, TrustDomain: res.TrustDomain, NodeName: res.NodeName, SerialNumber: res.SerialNumber, IssuingCAID: res.IssuingCAID, NotBefore: res.NotBefore.UTC(), NotAfter: res.NotAfter.UTC(), HubPublicKey: res.HubPublicKey, HubKeyID: res.HubKeyID, EnrolledAt: nowFn().UTC()}
	if err = store.activate(res, &pending, key, persisted); err != nil {
		return nil, err
	}
	// Cleanup is not the commit point: the active pointer protects the identity
	// even if power is lost before this best-effort checkpoint removal.
	_ = store.root.Remove("pending_enrollment.json")
	_ = store.root.Remove("node.key")
	_ = store.syncDir(".")
	return persisted, nil
}

func validateHTTPSURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", errors.New("enrollment endpoint must be an HTTPS origin without credentials, query, fragment, or path")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return "", errors.New("invalid enrollment endpoint port")
	}
	if port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return "", errors.New("invalid enrollment endpoint port")
		}
	}
	if port == "443" {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "https://" + host, nil
}

func buildVerifiedHTTPSClient(caCertPath string) (*http.Client, error) {
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: false, // explicitly forbidden to bypass TLS verification
	}
	if strings.TrimSpace(caCertPath) != "" {
		if err := ensureNoSymlink(caCertPath); err != nil {
			return nil, err
		}
		caPEM, err := os.ReadFile(caCertPath)
		if err != nil {
			return nil, fmt.Errorf("read --ca-cert: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("no valid certificates found in --ca-cert")
		}
		tlsCfg.RootCAs = pool
	}
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{TLSClientConfig: tlsCfg},
	}, nil
}

func callBootstrap(ctx context.Context, client *http.Client, endpoint, token string) (*bootstrapResponse, error) {
	var out bootstrapResponse
	if err := postJSON(ctx, client, endpoint+"/api/enrollment/v1/bootstrap", map[string]string{"token": token}, &out); err != nil {
		return nil, err
	}
	if out.NodeUUID == "" || out.TrustDomain == "" || out.GrantID == "" {
		return nil, errors.New("bootstrap response missing server-assigned identity")
	}
	return &out, nil
}

func callRedeem(ctx context.Context, client *http.Client, endpoint, token, requestID, csrPEM string) (*enrollResponse, error) {
	var out enrollResponse
	if err := postJSON(ctx, client, endpoint+"/api/enrollment/v1/redeem", map[string]string{
		"token":      token,
		"request_id": requestID,
		"csr_pem":    csrPEM,
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func recoverLostEnrollment(ctx context.Context, client *http.Client, endpoint, token string, pending *pendingState, privKey ed25519.PrivateKey) (*enrollResponse, error) {
	var ch challengeResponse
	if err := postJSON(ctx, client, endpoint+"/api/enrollment/v1/recover/challenge", map[string]string{
		"token":      token,
		"request_id": pending.RequestID,
		"csr_pem":    pending.CSRPEM,
	}, &ch); err != nil {
		return nil, err
	}
	if ch.GrantID != pending.GrantID || ch.RequestID != pending.RequestID || ch.ChallengeID == "" || ch.Nonce == "" {
		return nil, errors.New("recovery challenge binding mismatch")
	}
	payload := []byte(recoverySignDomain + ch.ChallengeID + "\x00" + ch.GrantID + "\x00" + pending.RequestID + "\x00" + ch.Nonce)
	sig := ed25519.Sign(privKey, payload)

	var out enrollResponse
	if err := postJSON(ctx, client, endpoint+"/api/enrollment/v1/recover/complete", map[string]string{
		"token":        token,
		"challenge_id": ch.ChallengeID,
		"request_id":   pending.RequestID,
		"csr_pem":      pending.CSRPEM,
		"signature":    base64.StdEncoding.EncodeToString(sig),
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func postJSON(ctx context.Context, client *http.Client, targetURL string, reqBody any, dst any) error {
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(rawReq))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(rawResp) > maxResponseBytes {
		return errors.New("hub enrollment response exceeded size limit")
	}
	var env apiEnvelope
	if err := json.Unmarshal(rawResp, &env); err != nil {
		return fmt.Errorf("malformed enrollment response (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || env.Status != "success" {
		return fmt.Errorf("enrollment failed (HTTP %d)", resp.StatusCode)
	}
	if err := json.Unmarshal(env.Data, dst); err != nil {
		return errors.New("malformed enrollment response data")
	}
	return nil
}

func validatePendingCSR(p *pendingState, pub ed25519.PublicKey) error {
	block, rest := pem.Decode([]byte(p.CSRPEM))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || strings.TrimSpace(string(rest)) != "" {
		return errors.New("invalid pending CSR")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return errors.New("invalid pending CSR")
	}
	key, ok := csr.PublicKey.(ed25519.PublicKey)
	if !ok || !key.Equal(pub) || csr.SignatureAlgorithm != x509.PureEd25519 || csr.CheckSignature() != nil || len(csr.URIs) != 1 || csr.URIs[0].String() != "spiffe://"+p.TrustDomain+"/node/"+p.NodeUUID {
		return errors.New("pending CSR identity/key binding mismatch")
	}
	return nil
}
func parseEnrollmentCertificates(raw string) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for strings.TrimSpace(raw) != "" {
		block, rest := pem.Decode([]byte(raw))
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("malformed certificate PEM")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("invalid X.509 certificate")
		}
		out = append(out, cert)
		raw = string(rest)
	}
	if len(out) == 0 {
		return nil, errors.New("empty certificate bundle")
	}
	return out, nil
}
func verifyIssuedCertificate(res *enrollResponse, p *pendingState, expectedPub ed25519.PublicKey, now time.Time) error {
	if res == nil || p == nil || res.NodeUUID != p.NodeUUID || res.TrustDomain != p.TrustDomain || res.GrantID != p.GrantID {
		return errors.New("returned identity does not match pending enrollment")
	}
	if err := validatePendingCSR(p, expectedPub); err != nil {
		return err
	}
	leafs, err := parseEnrollmentCertificates(res.CertificatePEM)
	if err != nil || len(leafs) != 1 {
		return errors.New("malformed leaf certificate PEM")
	}
	leaf := leafs[0]
	pub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok || !pub.Equal(expectedPub) {
		return errors.New("returned certificate public key does not match local node private key")
	}
	if leaf.SignatureAlgorithm != x509.PureEd25519 || leaf.IsCA || !leaf.BasicConstraintsValid || leaf.KeyUsage != x509.KeyUsageDigitalSignature || len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || len(leaf.UnknownExtKeyUsage) != 0 {
		return errors.New("invalid client certificate algorithms or usages")
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "spiffe://"+p.TrustDomain+"/node/"+p.NodeUUID || len(leaf.DNSNames) != 0 || len(leaf.IPAddresses) != 0 || len(leaf.EmailAddresses) != 0 {
		return errors.New("returned certificate SAN does not match pending identity")
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || !leaf.NotBefore.Equal(res.NotBefore) || !leaf.NotAfter.Equal(res.NotAfter) || leaf.SerialNumber.Sign() <= 0 || leaf.SerialNumber.BitLen() > 127 || fmt.Sprintf("%032x", leaf.SerialNumber) != res.SerialNumber {
		return errors.New("certificate time or serial metadata mismatch")
	}
	chain, err := parseEnrollmentCertificates(res.ChainPEM)
	if err != nil || len(chain) != 2 || !bytes.Equal(chain[0].Raw, leaf.Raw) {
		return errors.New("invalid client certificate chain")
	}
	issuer := chain[1]
	if !issuer.IsCA || !issuer.BasicConstraintsValid || !issuer.MaxPathLenZero || issuer.MaxPathLen != 0 || issuer.SignatureAlgorithm != x509.PureEd25519 || issuer.KeyUsage&x509.KeyUsageCertSign == 0 || leaf.NotAfter.After(issuer.NotAfter) {
		return errors.New("invalid issuing CA")
	}
	if _, ok := issuer.PublicKey.(ed25519.PublicKey); !ok {
		return errors.New("issuing CA must use Ed25519")
	}
	caID := hex.EncodeToString(issuer.SubjectKeyId)
	if caID == "" {
		sum := sha256.Sum256(issuer.RawSubjectPublicKeyInfo)
		caID = hex.EncodeToString(sum[:20])
	}
	if caID != res.IssuingCAID {
		return errors.New("issuing CA metadata mismatch")
	}
	roots, err := parseEnrollmentCertificates(p.ClientCARootsPEM)
	if err != nil {
		return err
	}
	rootPool := x509.NewCertPool()
	for _, root := range roots {
		if !root.IsCA || root.CheckSignatureFrom(root) != nil || root.SignatureAlgorithm != x509.PureEd25519 {
			return errors.New("invalid pinned client CA root")
		}
		if _, ok := root.PublicKey.(ed25519.PublicKey); !ok {
			return errors.New("client root must use Ed25519")
		}
		rootPool.AddCert(root)
	}
	intermediates := x509.NewCertPool()
	intermediates.AddCert(issuer)
	if _, err = leaf.Verify(x509.VerifyOptions{Roots: rootPool, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return errors.New("client certificate does not chain to pinned enrollment roots")
	}
	hubPub, err := v2.ParsePublicKey(res.HubPublicKey)
	if err != nil || v2.PublicKeyID(hubPub) != res.HubKeyID {
		return errors.New("invalid Hub ticket verification key or ID")
	}
	return nil
}

func createNodeCSRPEM(priv ed25519.PrivateKey, nodeUUID, trustDomain string) ([]byte, error) {
	uri, err := url.Parse("spiffe://" + trustDomain + "/node/" + nodeUUID)
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: nodeUUID},
		URIs:    []*url.URL{uri},
	}, priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func ensureNoSymlink(path string) error {
	info, err := os.Lstat(path)
	if err == nil && (info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("symlink forbidden at %s", path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if pInfo, pErr := os.Lstat(parent); pErr == nil && (pInfo.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("symlink forbidden at parent directory %s", parent)
	}
	return nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NormalizeEndpoint applies enrollment's strict HTTPS-origin policy to the
// separately configured machine endpoint as well.
func NormalizeEndpoint(raw string) (string, error) { return validateHTTPSURL(raw) }

// ValidateIdentity reuses the full enrollment certificate policy when loading
// an immutable identity generation for transport, without trusting metadata
// merely because the local files parse successfully.
func ValidateIdentity(metadata *PersistedIdentity, pair tls.Certificate, roots []byte, now time.Time) error {
	if metadata == nil || len(pair.Certificate) != 2 {
		return errors.New("incomplete active identity")
	}
	key, ok := pair.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		return errors.New("active identity key is not Ed25519")
	}
	csr, err := createNodeCSRPEM(key, metadata.NodeUUID, metadata.TrustDomain)
	if err != nil {
		return err
	}
	leaf := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	chain := append(append([]byte(nil), leaf...), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[1]})...)
	pending := &pendingState{GrantID: "local-generation", NodeUUID: metadata.NodeUUID, TrustDomain: metadata.TrustDomain, CSRPEM: string(csr), ClientCARootsPEM: string(roots)}
	response := &enrollResponse{GrantID: pending.GrantID, NodeUUID: metadata.NodeUUID, TrustDomain: metadata.TrustDomain, SerialNumber: metadata.SerialNumber, IssuingCAID: metadata.IssuingCAID, NotBefore: metadata.NotBefore, NotAfter: metadata.NotAfter, CertificatePEM: string(leaf), ChainPEM: string(chain), HubPublicKey: metadata.HubPublicKey, HubKeyID: metadata.HubKeyID}
	return verifyIssuedCertificate(response, pending, key.Public().(ed25519.PublicKey), now)
}
