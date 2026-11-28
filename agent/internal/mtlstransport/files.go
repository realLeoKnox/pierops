package mtlstransport

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

func readServerCA(path string) ([]byte, error) {
	invalid := errors.New("HTTPS Server CA file has unsafe path, owner or permissions")
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, invalid
	}
	for current := abs; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil || !trustedOwner(info) {
			return nil, invalid
		}
		alias := (current == "/var" || current == "/tmp") && info.Mode()&os.ModeSymlink != 0
		if !alias && (info.Mode()&os.ModeSymlink != 0 || (info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0)) {
			return nil, invalid
		}
		if current == filepath.Dir(current) {
			break
		}
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, invalid
	}
	root, err := os.OpenRoot(filepath.Dir(canonical))
	if err != nil {
		return nil, invalid
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(canonical), os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, invalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !trustedOwner(info) || info.Mode().Perm()&0022 != 0 || info.Size() > 1024*1024 {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, 1024*1024+1))
	if err != nil || len(raw) > 1024*1024 {
		return nil, invalid
	}
	return raw, nil
}
