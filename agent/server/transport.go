package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari-agent/dnsresolver"
	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
)

var hubTransportMu sync.RWMutex
var hubTransport *mtlstransport.Client

// ConfigureHubTransport runs before local capabilities or network workers are
// started. mTLS cannot coexist with a legacy token, discovery, or TLS bypass.
func ConfigureHubTransport() error {
	mode := strings.TrimSpace(flags.AuthMode)
	if mode == "" {
		mode = "legacy"
	}
	flags.AuthMode = mode
	if mode != "legacy" && mode != "mtls" {
		return errors.New("auth_mode must be legacy or mtls")
	}
	if mode == "legacy" {
		return nil
	}
	if flags.Token != "" || flags.AutoDiscoveryKey != "" || flags.IgnoreUnsafeCert {
		return errors.New("mTLS mode forbids legacy credentials, auto-discovery and TLS verification bypass")
	}
	client, err := mtlstransport.New(mtlstransport.Options{Endpoint: flags.Endpoint, StateDir: flags.IdentityDir, ServerCA: flags.ServerCACert, DialContext: dnsresolver.GetDialContextWithPreference(15*time.Second, flags.PreferIPVersion)})
	if err != nil {
		return err
	}
	metadata := client.Metadata()
	if flags.NodeUUID != "" && flags.NodeUUID != metadata.NodeUUID {
		client.Close()
		return errors.New("configured node UUID does not match certificate identity")
	}
	if flags.HubPublicKey != "" && strings.TrimSpace(flags.HubPublicKey) != metadata.HubPublicKey {
		client.Close()
		return errors.New("configured Hub ticket public key does not match enrolled identity")
	}
	flags.NodeUUID = metadata.NodeUUID
	flags.HubPublicKey = metadata.HubPublicKey
	flags.Endpoint = client.Endpoint()
	hubTransportMu.Lock()
	old := hubTransport
	hubTransport = client
	hubTransportMu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}
func currentHubTransport() *mtlstransport.Client {
	hubTransportMu.RLock()
	defer hubTransportMu.RUnlock()
	return hubTransport
}
func ConfirmHubIdentity(ctx context.Context) error {
	if flags.AuthMode != "mtls" {
		return nil
	}
	client := currentHubTransport()
	if client == nil {
		return errors.New("mTLS transport is not initialized")
	}
	if err := client.ResumeRotation(ctx); err != nil {
		return err
	}
	return client.Confirm(ctx)
}

type unavailableHubTransport struct{}

func (unavailableHubTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("mTLS transport is unavailable; legacy fallback is forbidden")
}
func hubHTTPClient(timeout time.Duration) *http.Client {
	if flags.AuthMode == "mtls" {
		if client := currentHubTransport(); client != nil {
			return client.HTTPClient(timeout)
		}
		return &http.Client{Transport: unavailableHubTransport{}, Timeout: timeout}
	}
	return dnsresolver.GetHTTPClientWithPreference(timeout, flags.PreferIPVersion)
}
func hubRPCURL() string {
	endpoint := strings.TrimSuffix(flags.Endpoint, "/") + "/api/clients/v2/rpc"
	if flags.AuthMode != "mtls" {
		endpoint += "?token=" + url.QueryEscape(flags.Token)
	}
	return endpoint
}
func mtlsWSDialer() *websocket.Dialer {
	if client := currentHubTransport(); client != nil {
		return client.WebSocketDialer(!flags.DisableCompression)
	}
	deny := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("mTLS transport is unavailable; legacy fallback is forbidden")
	}
	return &websocket.Dialer{NetDialContext: deny, NetDialTLSContext: deny, HandshakeTimeout: 10 * time.Second}
}

// ValidateIdentityFileRoots keeps the transport private-key store outside the
// remotely managed filesystem, even if an overly broad parent was configured.
func ValidateIdentityFileRoots(roots []string) error {
	if flags.AuthMode != "mtls" {
		return nil
	}
	identity, err := filepath.Abs(flags.IdentityDir)
	if err != nil {
		return err
	}
	identity, err = filepath.EvalSymlinks(identity)
	if err != nil {
		return err
	}
	contains := func(parent, child string) bool {
		relative, err := filepath.Rel(parent, child)
		return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
	}
	for _, root := range roots {
		absolute, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		absolute, err = filepath.EvalSymlinks(absolute)
		if err != nil {
			return err
		}
		if contains(absolute, identity) || contains(identity, absolute) {
			return errors.New("remote file roots must not overlap the machine identity private-key directory")
		}
	}
	return nil
}

func RunIdentityRenewal(ctx context.Context, onFailure func(error)) {
	if flags.AuthMode != "mtls" {
		return
	}
	if client := currentHubTransport(); client != nil {
		client.RunRenewal(ctx, onFailure)
	}
}

func CloseHubTransport() {
	hubTransportMu.Lock()
	client := hubTransport
	hubTransport = nil
	hubTransportMu.Unlock()
	if client != nil {
		client.Close()
	}
}
