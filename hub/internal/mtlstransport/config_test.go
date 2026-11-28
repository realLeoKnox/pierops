package mtlstransport

import "testing"

func TestDedicatedListenerDisabledByDefaultAndRejectsPartialConfig(t *testing.T) {
	for _, key := range []string{"PIEROPS_MTLS_LISTEN", "PIEROPS_MTLS_SERVER_CERT", "PIEROPS_MTLS_SERVER_KEY", "PIEROPS_MTLS_SERVER_CA"} {
		t.Setenv(key, "")
	}
	config, err := FromEnv(nil, nil)
	if err != nil || config != nil {
		t.Fatalf("listener enabled without explicit configuration: %v", err)
	}
	t.Setenv("PIEROPS_MTLS_LISTEN", "127.0.0.1:0")
	if _, err := FromEnv(nil, nil); err == nil {
		t.Fatal("partial TLS configuration accepted")
	}
}
