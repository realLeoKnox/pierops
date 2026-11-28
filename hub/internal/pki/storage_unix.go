//go:build unix

package pki

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

func verifyFileOwnership(info os.FileInfo, path string) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	euid := uint32(os.Geteuid())
	if euid != 0 && st.Uid != euid && st.Uid != 0 {
		return fmt.Errorf("%w: unexpected owner uid %d on %s", ErrInvalidConfig, st.Uid, path)
	}
	return nil
}

func openRegularNoFollow(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, fmt.Errorf("%w: %s", ErrSymlinkForbidden, path)
		}
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("path %s is not a regular file", path)
	}
	if err := verifyFileOwnership(info, path); err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, nil, fmt.Errorf("file %s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, info, nil
}
