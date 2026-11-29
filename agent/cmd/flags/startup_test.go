package flags_pkg

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCapturedDiagnosticDoesNotStoreRuntimeSecrets(t *testing.T) {
	old := GlobalConfig
	GlobalConfig = &Config{Token: "test-only-node-credential", AutoDiscoveryKey: "test-only-discovery-credential", EnableExec: false}
	defer func() { GlobalConfig = old }()
	if err := CaptureStartupConfig(map[string]any{"debug_secret": "test-only-extra-credential"}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(StartupConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{GlobalConfig.Token, GlobalConfig.AutoDiscoveryKey, "test-only-extra-credential"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("diagnostic captured a secret")
		}
	}
	if GlobalConfig.Token != "test-only-node-credential" || GlobalConfig.AutoDiscoveryKey != "test-only-discovery-credential" {
		t.Fatal("redaction changed authentication configuration")
	}
}
