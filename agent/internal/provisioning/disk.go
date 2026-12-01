package provisioning

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxStateBytes = 256 * 1024

type diskStore struct {
	root    *os.Root
	release func()
	hook    func(string) error // deterministic crash-boundary tests; never configured by runtime
}

func randomName() (string, error) {
	var b [16]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}
func openDiskStore(path string) (*diskStore, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// macOS /var and /tmp are system aliases. Resolve their existing ancestor,
	// then validate every directory of the canonical path before pinning it.
	ancestor := abs
	var suffix []string
	for {
		_, e := os.Lstat(ancestor)
		if e == nil {
			break
		}
		if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		suffix = append(suffix, filepath.Base(ancestor))
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return nil, e
		}
		ancestor = parent
	}
	canonical, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return nil, err
	}
	// Only system-owned /var and /tmp aliases are permitted; a user-selected
	// symlink (including the final state directory) is rejected.
	for p := ancestor; ; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 && p != "/var" && p != "/tmp" {
			return nil, errors.New("symlink in configuration path")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		canonical = filepath.Join(canonical, suffix[i])
	}
	for p := canonical; ; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return nil, errors.New("invalid configuration directory")
			}
			if e = checkOwner(info); e != nil {
				return nil, e
			}
			if info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
				return nil, errors.New("configuration ancestor is writable by other users")
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("configuration directory must have mode 0700")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	info, err = root.Stat(".")
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		root.Close()
		return nil, errors.New("insecure pinned configuration directory")
	}
	if err = checkOwner(info); err != nil {
		root.Close()
		return nil, err
	}
	release, err := lockStore(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &diskStore{root: root, release: release}, nil
}
func (s *diskStore) close() { s.release(); s.root.Close() }
func (s *diskStore) read(name string) ([]byte, error) {
	limit := int64(maxStateBytes)
	if strings.HasPrefix(name, "recovery-page-") {
		limit = 3 * 1024 * 1024
	}
	if name == "trust.json" {
		limit = 8 * 1024 * 1024
	}
	// Reject symlinks in every relative component; all directories are inside
	// the private pinned root and cannot be replaced by other users.
	for p := name; p != "."; p = filepath.Dir(p) {
		info, e := s.root.Lstat(p)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("symlink in configuration store")
		}
		if p == name && !info.Mode().IsRegular() {
			return nil, errors.New("invalid configuration file")
		}
		if e = checkOwner(info); e != nil {
			return nil, e
		}
		if info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("insecure configuration file permissions")
		}
	}
	f, err := s.root.OpenFile(name, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("invalid configuration file")
	}
	if err := checkOwner(info); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, limit+1))
}
func (s *diskStore) syncDir(name string) error {
	f, err := s.root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (s *diskStore) write(name string, data []byte) error {
	if info, e := s.root.Lstat(name); e == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("invalid configuration destination")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	nonce, err := randomName()
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(name), ".tmp-"+nonce)
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(tmp)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if s.hook != nil {
		if err = s.hook("before_rename"); err != nil {
			return err
		}
	}
	if err = s.root.Rename(tmp, name); err != nil {
		return err
	}
	if s.hook != nil {
		if err = s.hook("after_rename"); err != nil {
			return err
		}
	}
	return s.syncDir(filepath.Dir(name))
}
