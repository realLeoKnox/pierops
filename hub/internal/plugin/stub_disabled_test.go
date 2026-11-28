//go:build !pierops_plugins

package plugin

import (
	"errors"
	"net/http"
	"testing"
)

func TestPluginRuntimeDisabledByDefault(t *testing.T) {
	if err := LoadAll(); err != nil {
		t.Fatalf("LoadAll should be no-op when disabled: %v", err)
	}
	if err := CloseAll(); err != nil {
		t.Fatalf("CloseAll should be no-op when disabled: %v", err)
	}
	if got := List(); len(got) != 0 {
		t.Fatalf("expected empty plugin list, got %d", len(got))
	}
	if err := SetEnabled("demo", true, true); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled from SetEnabled, got %v", err)
	}
	if _, err := InstallZip("/tmp/fake.zip"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled from InstallZip, got %v", err)
	}
	if _, err := ResolvePublicFile("demo", "index.html"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled from ResolvePublicFile, got %v", err)
	}
	sentinel := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	if WrapHandler(sentinel) == nil || HTMLInjectHandler(sentinel) == nil {
		t.Fatal("handler wrappers must pass through next handler")
	}
}
