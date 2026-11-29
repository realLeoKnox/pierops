package v2

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

func TestStartupProjectionDoesNotExposeCredentialsOrMutateInput(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := FormatPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	secret := "test-only diagnostic credential"
	source := map[string]any{"token": secret, "AutoDiscoveryKey": secret, "endpoint": "https://test-user:test-password@hub.example.invalid/?secret=test-query#test-fragment", "hub_public_key": encoded, "enable_exec": false, "interval": float64(0), "nested": map[string]any{"password": secret, "array": []any{map[string]any{"private_key": secret}}}}
	projected := RedactStartupConfig(source)
	raw, err := json.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{secret, "test-user", "test-password", "test-query", "test-fragment"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("credential survived projection")
		}
	}
	if projected["hub_public_key"] != encoded || projected["enable_exec"] != false || projected["interval"] != float64(0) {
		t.Fatal("non-secret fields changed")
	}
	if source["token"] != secret {
		t.Fatal("runtime credential changed")
	}
	projected["nested"].(map[string]any)["password"] = "changed"
	if source["nested"].(map[string]any)["password"] != secret {
		t.Fatal("snapshot shares nested objects")
	}
	if got := RedactStartupConfig(map[string]any{"hub_public_key": secret}); got["hub_public_key"] != "[redacted]" {
		t.Fatal("invalid public-key field echoed as diagnostic")
	}
}
