// Package mtlstransport is the Agent's single verified transport for all Hub
// HTTP and WebSocket channels. Legacy credentials and TLS bypass are absent.
package mtlstransport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari-agent/internal/enrollment"
)

type Options struct {
	Endpoint, StateDir, ServerCA string
	DialContext                  func(context.Context, string, string) (net.Conn, error)
}
type Client struct {
	endpoint    string
	stateDir    string
	roots       *x509.CertPool
	dial        func(context.Context, string, string) (net.Conn, error)
	mu          sync.RWMutex
	metadata    *enrollment.PersistedIdentity
	certificate tls.Certificate
	clientRoots []byte
	transport   *http.Transport
	rotationMu  sync.Mutex
	connections map[*trackedConnection]struct{}
	closed      bool
}

func New(options Options) (*Client, error) {
	endpoint, err := enrollment.NormalizeEndpoint(options.Endpoint)
	if err != nil {
		return nil, err
	}
	metadata, pair, clientRoots, err := enrollment.LoadIdentity(options.StateDir)
	if err != nil {
		return nil, err
	}
	if err = enrollment.ValidateIdentity(metadata, pair, clientRoots, time.Now().UTC()); err != nil {
		rotation, e := enrollment.OpenRotation(options.StateDir, endpoint, false, time.Now().UTC())
		if e != nil || rotation == nil {
			return nil, err
		}
		if !rotation.HasResponse() {
			rotation.Close()
			return nil, err
		}
		metadata, pair, clientRoots, e = rotation.Candidate(time.Now().UTC())
		rotation.Close()
		if e != nil {
			return nil, e
		}
	}
	var roots *x509.CertPool
	if options.ServerCA != "" {
		raw, err := readServerCA(options.ServerCA)
		if err != nil {
			return nil, errors.New("cannot read separate HTTPS Server CA")
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(raw) {
			return nil, errors.New("invalid HTTPS Server CA bundle")
		}
	} else {
		roots, err = x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
	}
	dial := options.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	client := newClient(endpoint, options.StateDir, roots, metadata, pair, clientRoots, dial)
	return client, nil
}
func newClient(endpoint, stateDir string, roots *x509.CertPool, metadata *enrollment.PersistedIdentity, pair tls.Certificate, clientRoots []byte, dial func(context.Context, string, string) (net.Conn, error)) *Client {
	client := &Client{endpoint: endpoint, stateDir: stateDir, roots: roots, dial: dial, metadata: metadata, certificate: pair, clientRoots: clientRoots, connections: make(map[*trackedConnection]struct{})}
	client.transport = &http.Transport{DialContext: dial, DialTLSContext: client.dialTLS, ForceAttemptHTTP2: false, MaxIdleConns: 16, MaxIdleConnsPerHost: 16, IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second}
	return client
}

func (c *Client) Metadata() enrollment.PersistedIdentity {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return *c.metadata
}
func (c *Client) Endpoint() string       { return c.endpoint }
func (c *Client) URL(path string) string { return c.endpoint + path }
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.closeConnections()
}
func (c *Client) closeConnections() {
	c.transport.CloseIdleConnections()
	c.mu.RLock()
	connections := make([]*trackedConnection, 0, len(c.connections))
	for conn := range c.connections {
		connections = append(connections, conn)
	}
	c.mu.RUnlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
}

type trackedConnection struct {
	net.Conn
	client   *Client
	once     sync.Once
	deadline *time.Timer
}

func (t *trackedConnection) Close() error {
	err := t.Conn.Close()
	t.once.Do(func() {
		t.client.mu.Lock()
		if t.deadline != nil {
			t.deadline.Stop()
		}
		delete(t.client.connections, t)
		t.client.mu.Unlock()
	})
	return err
}

func (c *Client) dialTLS(ctx context.Context, network, address string) (net.Conn, error) {
	endpoint, _ := url.Parse(c.endpoint)
	expectedAddress := endpoint.Host
	if endpoint.Port() == "" {
		expectedAddress = net.JoinHostPort(endpoint.Hostname(), "443")
	}
	if !strings.EqualFold(address, expectedAddress) {
		return nil, errors.New("TLS destination does not match configured Hub")
	}
	requestedClientCert := false
	usedSerial := ""
	usedNotAfter := time.Time{}
	config := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: c.roots, ServerName: endpoint.Hostname(), SessionTicketsDisabled: true, NextProtos: []string{"http/1.1"}}
	config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		requestedClientCert = true
		c.mu.RLock()
		defer c.mu.RUnlock()
		if c.certificate.Leaf == nil || time.Now().Before(c.certificate.Leaf.NotBefore) || !time.Now().Before(c.certificate.Leaf.NotAfter) {
			return nil, errors.New("node certificate is outside its validity window")
		}
		usedSerial = c.metadata.SerialNumber
		usedNotAfter = c.certificate.Leaf.NotAfter
		pair := c.certificate
		return &pair, nil
	}
	raw, err := c.dial(ctx, network, address)
	if err != nil {
		return nil, err
	}
	secure := tls.Client(raw, config)
	deadlineCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err = secure.HandshakeContext(deadlineCtx); err != nil {
		_ = secure.Close()
		return nil, err
	}
	if !requestedClientCert {
		_ = secure.Close()
		return nil, errors.New("Hub did not require a client certificate")
	}
	state := secure.ConnectionState()
	if len(state.PeerCertificates) == 0 || state.PeerCertificates[0].IsCA || len(state.PeerCertificates[0].ExtKeyUsage) != 1 || state.PeerCertificates[0].ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		_ = secure.Close()
		return nil, errors.New("dedicated HTTPS ServerAuth certificate required")
	}

	if state.Version != tls.VersionTLS13 || state.DidResume || len(state.VerifiedChains) == 0 {
		_ = secure.Close()
		return nil, errors.New("verified full TLS 1.3 handshake required")
	}
	// Even an administrator-installed system root cannot accidentally reuse
	// the ClientAuth hierarchy as this connection's HTTPS ServerAuth trust.
	c.mu.RLock()
	clientRoots := append([]byte(nil), c.clientRoots...)
	clientCerts := append([][]byte(nil), c.certificate.Certificate...)
	c.mu.RUnlock()
	// Certificate roots are parsed explicitly to compare complete DER, not CNs.
	roots, err := parseCertificates(clientRoots)
	if err != nil {
		_ = secure.Close()
		return nil, err
	}
	for _, chain := range state.VerifiedChains {
		for _, cert := range chain {
			for _, root := range roots {
				if bytes.Equal(cert.Raw, root.Raw) {
					_ = secure.Close()
					return nil, errors.New("ClientAuth CA cannot be HTTPS Server CA")
				}
			}
			for _, clientCert := range clientCerts {
				if bytes.Equal(cert.Raw, clientCert) {
					_ = secure.Close()
					return nil, errors.New("client identity material cannot authenticate Hub HTTPS")
				}
			}
		}
	}
	c.mu.Lock()
	if c.closed || usedSerial != c.metadata.SerialNumber {
		c.mu.Unlock()
		_ = secure.Close()
		return nil, errors.New("identity transport is closed")
	}
	tracked := &trackedConnection{Conn: secure, client: c}
	c.connections[tracked] = struct{}{}
	tracked.deadline = time.AfterFunc(time.Until(usedNotAfter), func() { _ = tracked.Close() })
	c.mu.Unlock()
	return tracked, nil
}

type originTransport struct{ client *Client }

func (t originTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	c := t.client
	c.mu.RLock()
	valid := !c.closed && c.certificate.Leaf != nil && !time.Now().Before(c.certificate.Leaf.NotBefore) && time.Now().Before(c.certificate.Leaf.NotAfter)
	c.mu.RUnlock()
	if !valid {
		return nil, errors.New("current node identity is unavailable or expired")
	}
	target, err := enrollment.NormalizeEndpoint(request.URL.Scheme + "://" + request.URL.Host)
	if err != nil || target != c.endpoint || request.URL.User != nil || (request.Host != "" && !strings.EqualFold(request.Host, request.URL.Host)) {
		return nil, errors.New("Hub request destination rejected")
	}
	if request.URL.Query().Get("token") != "" || request.URL.Query().Get("Authorization") != "" || request.Header.Get("Authorization") != "" {
		return nil, errors.New("legacy credentials forbidden in mTLS mode")
	}
	return c.transport.RoundTrip(request)
}
func (c *Client) HTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{Transport: originTransport{c}, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (c *Client) WebSocketDialer(compression bool) *websocket.Dialer {
	return &websocket.Dialer{HandshakeTimeout: 15 * time.Second, NetDialTLSContext: c.dialTLS, NetDialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("plaintext WebSocket forbidden in mTLS mode")
	}, EnableCompression: compression}
}
func (c *Client) Confirm(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, "POST", c.URL("/api/agent/identity/confirm"), strings.NewReader("{}"))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.HTTPClient(15 * time.Second).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 32*1024+1))
	if err != nil {
		return errors.New("identity confirmation response unavailable")
	}
	if len(raw) > 32*1024 || response.StatusCode != 200 {
		return errors.New("Hub identity confirmation rejected")
	}
	var envelope struct {
		Status string `json:"status"`
		Data   struct {
			NodeUUID string `json:"node_uuid"`
			Serial   string `json:"serial_number"`
			Mode     string `json:"auth_mode"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return errors.New("invalid identity confirmation response")
	}
	metadata := c.Metadata()
	if envelope.Status != "success" || envelope.Data.NodeUUID != metadata.NodeUUID || envelope.Data.Serial != metadata.SerialNumber || envelope.Data.Mode != "mtls_only" {
		return errors.New("identity confirmation binding mismatch")
	}
	return nil
}
