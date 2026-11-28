//go:build !pierops_notifications

// Package notifications is a no-op in default PierOps builds where built-in
// outbound notification channels are compiled out (enable with -tags pierops_notifications).
package notifications

// Initialize registers no built-in notification channels in default builds.
func Initialize() error {
	return nil
}

// Shutdown is a no-op when built-in notification channels are compiled out.
func Shutdown() error {
	return nil
}
