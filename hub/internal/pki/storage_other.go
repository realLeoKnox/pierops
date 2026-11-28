//go:build !unix

package pki

import (
	"fmt"
	"os"
)

func verifyFileOwnership(_ os.FileInfo, _ string) error {
	return nil
}

func openRegularNoFollow(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%w: %s", ErrSymlinkForbidden, path)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("path %s is not a regular file", path)
	}
	if info.Size() > maxBytes {
		return nil, nil, fmt.Errorf("file %s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return data, info, nil
}
