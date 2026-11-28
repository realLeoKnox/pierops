//go:build !linux

package nethelper

import (
	"net"
	"os"
)

// On non-Linux platforms (used for local unit tests), fall back to current
// process UID when SO_PEERCRED is unavailable. Production net-helper runs on Linux.
func peerCredUID(_ *net.UnixConn) (int, error) {
	return os.Getuid(), nil
}
