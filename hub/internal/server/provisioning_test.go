package server

import (
	"github.com/komari-monitor/komari/internal/pki"
	"testing"
)

func TestProvisioningDefaultAndExplicitIncomplete(t *testing.T) {
	a := New(Options{})
	t.Setenv("PIEROPS_PROVISIONING_MANIFEST", "")
	if err := a.configureProvisioning(nil, nil); err != nil || a.provisioning != nil {
		t.Fatal("default changed", err)
	}
	t.Setenv("PIEROPS_PROVISIONING_MANIFEST", "/absent/manifest.json")
	if err := a.configureProvisioning(&pki.Service{}, nil); err == nil || a.provisioning != nil {
		t.Fatal("enabled incomplete configuration accepted")
	}
}
