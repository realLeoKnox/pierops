package fabric

import (
	"errors"
	"os"
	"strings"
)

var ErrBackgroundPaused = errors.New("Fabric background work is paused")

// This process-local switch is intentionally outside the restored database.
// An unrecognized value must not accidentally resume unattended work.
func BackgroundPaused() bool {
	raw, set := os.LookupEnv("PIEROPS_FABRIC_PAUSED")
	if !set {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "false", "0":
		return false
	default:
		return true
	}
}
