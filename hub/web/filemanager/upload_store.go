package filemanager

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"os"
	"path/filepath"
	"time"
)

const uploadSessionDir = "data/.uploading"

func validSessionID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122
}
func sessionFileName(id string) (string, error) {
	if !validSessionID(id) {
		return "", ErrUnknownToken
	}
	return ".komari-upload-" + id + ".json", nil
}
func openUploadRoot(dir string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	for _, path := range []string{filepath.Dir(dir), dir} {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0022 != 0 {
			return nil, errors.New("unsafe upload state directory")
		}
	}
	return os.OpenRoot(dir)
}
func loadUploadSessionFrom(dir, id string) (*persistedUploadSession, error) {
	name, err := sessionFileName(id)
	if err != nil {
		return nil, ErrUnknownToken
	}
	root, err := openUploadRoot(dir, false)
	if err != nil {
		return nil, ErrUnknownToken
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64*1024 {
		return nil, ErrUnknownToken
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, ErrUnknownToken
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if err != nil || len(raw) > 64*1024 {
		return nil, ErrUnknownToken
	}
	var restored persistedUploadSession
	if json.Unmarshal(raw, &restored) != nil || restored.ID != id || restored.UUID == "" || restored.Path == "" || restored.Owner == "" || restored.ExpiresAt.IsZero() || restored.Size < 0 || restored.Size > MaxUploadSize || restored.NextOffset < 0 || restored.NextOffset > restored.Size {
		return nil, ErrUnknownToken
	}
	if !time.Now().Before(restored.ExpiresAt) {
		_ = root.Remove(name)
		return nil, ErrUnknownToken
	}
	return &restored, nil
}
func removeUploadSessionFrom(dir, id string) {
	name, err := sessionFileName(id)
	if err != nil {
		return
	}
	root, err := openUploadRoot(dir, false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(name)
}
func persistUploadSession(dir, id string, raw []byte) error {
	name, err := sessionFileName(id)
	if err != nil {
		return err
	}
	if len(raw) > 64*1024 {
		return errors.New("upload state too large")
	}
	root, err := openUploadRoot(dir, true)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".pending-" + uuid.NewString()
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if _, err = file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
