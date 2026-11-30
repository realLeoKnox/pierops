package flags_pkg

import "testing"

func TestProvisioningCapabilitiesExcludeLegacyFeatureMarkers(t *testing.T) {
	config := &Config{}
	if len(config.Capabilities()) == 0 || len(config.ProvisioningCapabilities()) != 0 {
		t.Fatal("transport markers leaked into provisioning")
	}
	config.EnableFileRead = true
	config.EnableExec = true
	got := config.ProvisioningCapabilities()
	if len(got) != 2 || got[0] != "command.exec" || got[1] != "file.read" {
		t.Fatal(got)
	}
	config.DisableWebSsh = true
	if len(config.ProvisioningCapabilities()) != 0 {
		t.Fatal("global local disable bypass")
	}
}
