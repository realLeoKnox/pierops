package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMTLSModeNeverFallsBackToLegacyTransport(t *testing.T) {
	original := *flags
	defer func() { *flags = original }()
	hubTransportMu.Lock()
	old := hubTransport
	hubTransport = nil
	hubTransportMu.Unlock()
	defer func() { hubTransportMu.Lock(); hubTransport = old; hubTransportMu.Unlock() }()
	var reached atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1) }))
	defer server.Close()
	flags.AuthMode = "mtls"
	flags.Endpoint = server.URL
	flags.Token = "test-only-old-token"
	request, _ := http.NewRequest("POST", hubRPCURL(), strings.NewReader("{}"))
	if strings.Contains(request.URL.RawQuery, "token") {
		t.Fatal("mTLS RPC URL retained legacy credential")
	}
	if _, err := hubHTTPClient(time.Second).Do(request); err == nil || reached.Load() != 0 {
		t.Fatal("uninitialized mTLS transport fell back to HTTP")
	}
	if conn, _, err := newWSDialer().Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil); err == nil {
		conn.Close()
		t.Fatal("uninitialized mTLS transport fell back to WebSocket")
	}
	if reached.Load() != 0 {
		t.Fatal("fallback request reached destination")
	}
	flags.Endpoint = "https://configured.example.invalid"
	transfer, err := buildFileTransferURL(map[string]any{"transfer_id": "operation-1", "transfer_token": "test-only-stream-token"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(transfer, "?token=") || strings.Contains(transfer, "&token=") || !strings.Contains(transfer, "transfer_token=") {
		t.Fatal("file stream authentication mixed legacy and machine credentials")
	}
}
func TestMTLSConfigurationRejectsAmbiguousAuthentication(t *testing.T) {
	original := *flags
	defer func() { *flags = original }()
	for _, sample := range []struct {
		mode, token, discovery string
		unsafe                 bool
	}{
		{mode: "unknown"}, {mode: "mtls", token: "test-only-token"}, {mode: "mtls", discovery: "test-only-discovery"}, {mode: "mtls", unsafe: true},
	} {
		flags.AuthMode = sample.mode
		flags.Token = sample.token
		flags.AutoDiscoveryKey = sample.discovery
		flags.IgnoreUnsafeCert = sample.unsafe
		if err := ConfigureHubTransport(); err == nil {
			t.Fatal("ambiguous authentication configuration accepted")
		}
	}
}

func TestRemoteFileRootsCannotExposeMachineIdentityKeys(t *testing.T) {
	original := *flags
	defer func() { *flags = original }()
	dir := t.TempDir()
	identity := filepath.Join(dir, "identity")
	workspace := filepath.Join(dir, "workspace")
	for _, path := range []string{identity, workspace} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	flags.AuthMode = "mtls"
	flags.IdentityDir = identity
	for _, root := range []string{identity, dir} {
		if err := ValidateIdentityFileRoots([]string{root}); err == nil {
			t.Fatal("identity directory exposed through file root")
		}
	}
	if err := ValidateIdentityFileRoots([]string{workspace}); err != nil {
		t.Fatal(err)
	}
}
