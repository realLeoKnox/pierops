//go:build unix

package provisioning

import (
	"errors"
	"os"
	"syscall"
)

const noFollow = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func checkOwner(info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (int(st.Uid) != os.Geteuid() && st.Uid != 0) {
		return errors.New("configuration fence path has untrusted owner")
	}
	if info.Mode().IsRegular() && st.Nlink != 1 {
		return errors.New("linked configuration fence file")
	}
	return nil
}
func lockStore(root *os.Root, create bool) (func(), error) {
	flags := os.O_RDONLY | noFollow
	if create {
		flags = os.O_CREATE | os.O_RDWR | noFollow
	}
	f, err := root.OpenFile(".fence.lock", flags, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("insecure configuration fence lock")
	}
	if err := checkOwner(info); err != nil {
		f.Close()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another configuration fence operation is running")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}
