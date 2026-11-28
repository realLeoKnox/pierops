//go:build !pierops_notifications

package notifications

import (
	"testing"

	"github.com/komari-monitor/komari/utils/messageSender"
)

func TestNotificationsDisabledByDefault(t *testing.T) {
	if err := Initialize(); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if channels := messageSender.ListNotificationChannels(); len(channels) != 0 {
		t.Fatalf("expected 0 built-in notification channels by default, got %d", len(channels))
	}
	if err := Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}
