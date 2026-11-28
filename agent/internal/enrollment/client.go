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
	"runtime"
	"strconv"
	"strings"
	"time"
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
// `node.key` (0600), `certificate.crt`, and `chain.crt` inside `StateDir`.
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
	Endpoint    string `json:"endpoint"`
	RequestID   string `json:"request_id"`
	GrantID     string `json:"grant_id"`
	NodeUUID    string `json:"node_uuid"`
	TrustDomain string `json:"trust_domain"`
	CSRPEM      string `json:"csr_pem"`
}

type apiEnvelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type bootstrapResponse struct {
	GrantID     string    `json:"grant_id"`
	NodeUUID    string    `json:"node_uuid"`
	TrustDomain string    `json:"trust_domain"`
	NodeName    string    `json:"node_name"`
	ExpiresAt   time.Time `json:"expires_at"`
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
	if err := ensureDir0700(stateDir); err != nil {
		return nil, err
	}

	httpClient, err := buildVerifiedHTTPSClient(opts.CACert)
	if err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	keyPath := filepath.Join(stateDir, "node.key")
	pendingPath := filepath.Join(stateDir, "pending_enrollment.json")
	certPath := filepath.Join(stateDir, "certificate.crt")
	chainPath := filepath.Join(stateDir, "chain.crt")
	idPath := filepath.Join(stateDir, "identity.json")

	privKey, err := loadOrGenerateEd25519Key(keyPath)
	if err != nil {
		return nil, err
	}

	var res *enrollResponse
	if pending, ok, pErr := loadPendingState(pendingPath); pErr != nil {
		return nil, pErr
	} else if ok {
		if pending.Endpoint != endpoint {
			return nil, fmt.Errorf("pending enrollment endpoint %q does not match requested %q", pending.Endpoint, endpoint)
		}
		res, err = recoverLostEnrollment(ctx, httpClient, endpoint, token, pending, privKey)
		if err != nil {
			return nil, err
		}
	} else {
		boot, bErr := callBootstrap(ctx, httpClient, endpoint, token)
		if bErr != nil {
			return nil, bErr
		}
		reqID, rErr := randomHex(16)
		if rErr != nil {
			return nil, rErr
		}
		csrPEM, cErr := createNodeCSRPEM(privKey, boot.NodeUUID, boot.TrustDomain)
		if cErr != nil {
			return nil, cErr
		}
		p := pendingState{
			Endpoint:    endpoint,
			RequestID:   "enr-" + reqID,
			GrantID:     boot.GrantID,
			NodeUUID:    boot.NodeUUID,
			TrustDomain: boot.TrustDomain,
			CSRPEM:      string(csrPEM),
		}
		rawPending, _ := json.MarshalIndent(p, "", "  ")
		if err := writeFileAtomic(pendingPath, rawPending, 0o600); err != nil {
			return nil, fmt.Errorf("persist pending enrollment checkpoint: %w", err)
		}
		res, err = callRedeem(ctx, httpClient, endpoint, token, p.RequestID, p.CSRPEM)
		if err != nil {
			return nil, err
		}
	}

	if err := verifyIssuedCertificate(res, privKey.Public().(ed25519.PublicKey), nowFn()); err != nil {
		return nil, err
	}

	persisted := &PersistedIdentity{
		NodeUUID:     res.NodeUUID,
		TrustDomain:  res.TrustDomain,
		NodeName:     res.NodeName,
		SerialNumber: res.SerialNumber,
		IssuingCAID:  res.IssuingCAID,
		NotBefore:    res.NotBefore.UTC(),
		NotAfter:     res.NotAfter.UTC(),
		HubPublicKey: res.HubPublicKey,
		HubKeyID:     res.HubKeyID,
		EnrolledAt:   nowFn().UTC(),
	}
	idJSON, err := json.MarshalIndent(persisted, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(certPath, []byte(res.CertificatePEM), 0o644); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(chainPath, []byte(res.ChainPEM), 0o644); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(idPath, idJSON, 0o600); err != nil {
		return nil, err
	}
	_ = os.Remove(pendingPath)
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

func verifyIssuedCertificate(res *enrollResponse, expectedPub ed25519.PublicKey, now time.Time) error {
	if res == nil || strings.TrimSpace(res.CertificatePEM) == "" || strings.TrimSpace(res.ChainPEM) == "" {
		return errors.New("enrollment response missing certificate or chain")
	}
	leafBlock, leafRest := pem.Decode([]byte(res.CertificatePEM))
	if leafBlock == nil || leafBlock.Type != "CERTIFICATE" || len(strings.TrimSpace(string(leafRest))) > 0 {
		return errors.New("malformed leaf certificate PEM")
	}
	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		return fmt.Errorf("parse leaf certificate: %w", err)
	}
	leafPub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok || !leafPub.Equal(expectedPub) {
		return errors.New("returned certificate public key does not match local node private key")
	}
	if leaf.IsCA || (leaf.KeyUsage&x509.KeyUsageCertSign) != 0 || (leaf.KeyUsage&x509.KeyUsageDigitalSignature) == 0 {
		return errors.New("returned certificate has invalid CA or KeyUsage flags")
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		return errors.New("returned certificate must carry exclusively ClientAuth EKU")
	}
	wantURI := "spiffe://" + res.TrustDomain + "/node/" + res.NodeUUID
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != wantURI {
		return fmt.Errorf("returned certificate URI SAN %v does not match %q", leaf.URIs, wantURI)
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return errors.New("returned certificate is outside its validity window")
	}

	// Parse chain and verify leaf was signed by the accompanying Issuing CA.
	var chainCerts []*x509.Certificate
	rest := []byte(res.ChainPEM)
	for len(strings.TrimSpace(string(rest))) > 0 {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil || blk.Type != "CERTIFICATE" {
			return errors.New("malformed certificate chain PEM")
		}
		c, cErr := x509.ParseCertificate(blk.Bytes)
		if cErr != nil {
			return cErr
		}
		chainCerts = append(chainCerts, c)
	}
	if len(chainCerts) < 2 || !bytes.Equal(chainCerts[0].Raw, leaf.Raw) {
		return errors.New("returned certificate chain is incomplete")
	}
	issuing := chainCerts[1]
	if !issuing.IsCA || !issuing.MaxPathLenZero || issuing.MaxPathLen != 0 {
		return errors.New("returned issuing CA violates MaxPathLen=0 constraint")
	}
	if err := leaf.CheckSignatureFrom(issuing); err != nil {
		return fmt.Errorf("leaf certificate signature against issuing CA failed: %w", err)
	}
	return nil
}

func loadOrGenerateEd25519Key(path string) (ed25519.PrivateKey, error) {
	if err := ensureNoSymlink(path); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		info, sErr := os.Lstat(path)
		if sErr != nil {
			return nil, sErr
		}
		if runtime.GOOS != "windows" && (info.Mode().Perm()&0o077) != 0 {
			return nil, fmt.Errorf("existing node key %s has permissive mode %04o", path, info.Mode().Perm())
		}
		blk, _ := pem.Decode(raw)
		if blk == nil {
			return nil, errors.New("malformed local node private key PEM")
		}
		parsed, pErr := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if pErr != nil {
			return nil, pErr
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, errors.New("local node key is not Ed25519")
		}
		return priv, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE" + " KEY", Bytes: der})
	if err := writeFileAtomic(path, pemBytes, 0o600); err != nil {
		return nil, err
	}
	return priv, nil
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

func loadPendingState(path string) (*pendingState, bool, error) {
	if err := ensureNoSymlink(path); err != nil {
		return nil, false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var st pendingState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, false, fmt.Errorf("corrupted pending_enrollment.json: %w", err)
	}
	return &st, true, nil
}

func ensureDir0700(dir string) error {
	if err := ensureNoSymlink(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Chmod(dir, 0o700)
	}
	return nil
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

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := ensureNoSymlink(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := ensureDir0700(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".enroll-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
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
