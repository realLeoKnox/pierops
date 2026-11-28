//go:build unix

package pki

import (
	"os"
	"path/filepath"
	"syscall"
)

func lockPKIDirectory(dir string) (func(), error)       { return lockPKIDirectoryMode(dir, false) }
func lockPKIDirectoryShared(dir string) (func(), error) { return lockPKIDirectoryMode(dir, true) }
func lockPKIDirectoryMode(dir string, shared bool) (func(), error) {
	if err := ensureSecureDir0700(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	file, err := root.OpenFile(".generation.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	root.Close()
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, ErrInvalidConfig
	}
	if err := verifyFileOwnership(info, filepath.Join(dir, ".generation.lock")); err != nil {
		file.Close()
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		file.Close()
		return nil, ErrInsecureKeyPermissions
	}
	operation := syscall.LOCK_EX
	if shared {
		operation = syscall.LOCK_SH
	}
	if err := syscall.Flock(int(file.Fd()), operation); err != nil {
		file.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); _ = file.Close() }, nil
}
