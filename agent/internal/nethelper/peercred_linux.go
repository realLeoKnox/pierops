//go:build linux

package nethelper

import (
	"fmt"
	"net"
	"syscall"
)

func peerCredUID(conn *net.UnixConn) (int, error) {
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var (
		uid     int
		credErr error
	)
	if err := rawConn.Control(func(fd uintptr) {
		cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if e != nil {
			credErr = e
			return
		}
		uid = int(cred.Uid)
	}); err != nil {
		return -1, err
	}
	if credErr != nil {
		return -1, fmt.Errorf("SO_PEERCRED failed: %w", credErr)
	}
	return uid, nil
}
