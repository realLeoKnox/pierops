package cmd

import (
	"strings"
	"testing"
)

func TestWarningDistinguishesServiceFromExecutionPrivileges(t *testing.T) {
	warning := newSecurityWarning("https://user:secret@hub.example.invalid:25775/path?token=secret", "root")
	message := warning.message()
	for _, want := range []string{"hub.example.invalid:25775", "Agent service account: root", "non-root execution user", "configured roots", "local policy"} {
		if !strings.Contains(message, want) {
			t.Fatal("missing security distinction", want)
		}
	}
	if strings.Contains(message, "secret") || strings.Contains(message, "on this device as root") {
		t.Fatal("misleading or secret warning", message)
	}
}
