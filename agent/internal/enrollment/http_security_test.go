package enrollment

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEnrollmentRejectsEndpointAmbiguity(t *testing.T) {
	for _, endpoint := range []string{"http://hub.example", "https://user:pass@hub.example", "https://hub.example/?token=secret", "https://hub.example/#fragment", "https://hub.example/api", "https://hub.example/%2f", "https://hub.example/?", "https://hub.example/#", "https://hub.example:invalid"} {
		if _, err := validateHTTPSURL(endpoint); err == nil {
			t.Errorf("ambiguous endpoint accepted: %q", endpoint)
		}
	}
	got, err := validateHTTPSURL(" https://HUB.example:443/ ")
	if err != nil || got != "https://hub.example" {
		t.Fatalf("canonical endpoint: %q %v", got, err)
	}
}
func TestEnrollmentNeverRedirectsCredentialBody(t *testing.T) {
	var stolen atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen.Add(1); w.WriteHeader(200) }))
	defer receiver.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", receiver.URL)
				w.WriteHeader(status)
			}))
			defer origin.Close()
			ca := filepath.Join(t.TempDir(), "ca.crt")
			os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}), 0600)
			client, err := buildVerifiedHTTPSClient(ca)
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			if err := postJSON(context.Background(), client, origin.URL, map[string]string{"token": "test-only-credential"}, &out); err == nil {
				t.Fatal("redirect accepted")
			}
			if stolen.Load() != 0 {
				t.Fatal("credential request reached downgrade destination")
			}
		})
	}
}
func TestEnrollmentDoesNotEchoRemoteError(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"status":"error","message":"test-only-credential\u001b[2J"}`))
	}))
	defer origin.Close()
	ca := filepath.Join(t.TempDir(), "ca.crt")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}), 0600)
	client, err := buildVerifiedHTTPSClient(ca)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	err = postJSON(context.Background(), client, origin.URL, map[string]string{"token": "test-only-credential"}, &out)
	if err == nil || strings.Contains(err.Error(), "test-only-credential") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("unsafe error: %v", err)
	}
}

func TestEnrollmentRejectsCrossOriginHTTPS307And308(t *testing.T) {
	var received atomic.Int32
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1); w.WriteHeader(200) }))
	defer destination.Close()
	for _, status := range []int{307, 308} {
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", destination.URL)
			w.WriteHeader(status)
		}))
		ca := filepath.Join(t.TempDir(), "ca.crt")
		os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}), 0600)
		client, err := buildVerifiedHTTPSClient(ca)
		if err != nil {
			t.Fatal(err)
		}
		var out any
		err = postJSON(context.Background(), client, origin.URL, map[string]string{"token": "test-only-secret-body"}, &out)
		origin.Close()
		if err == nil || received.Load() != 0 {
			t.Fatalf("cross-origin redirect accepted: %v, requests=%d", err, received.Load())
		}
	}
}
