package filemanager

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUploadIDsCannotReadOrDeleteNeighboringJSONOrFollowLinks(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "uploads")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(parent, "important.json")
	content := []byte(`{"configuration":"preserve me"}`)
	if err := os.WriteFile(victim, content, 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../important", "../../important", "/important", "..\\important", "urn:uuid:" + uuid.NewString(), strings.Repeat("a", 4096), "x", ""} {
		if _, err := loadUploadSessionFrom(dir, id); !errors.Is(err, ErrUnknownToken) {
			t.Fatal("unsafe ID accepted", id)
		}
		removeUploadSessionFrom(dir, id)
		if raw, err := os.ReadFile(victim); err != nil || string(raw) != string(content) {
			t.Fatal("unsafe ID touched neighboring JSON", err)
		}
	}
	id := uuid.NewString()
	name, _ := sessionFileName(id)
	if err := os.Symlink(victim, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadUploadSessionFrom(dir, id); err == nil {
		t.Fatal("symlink upload state accepted")
	}
	removeUploadSessionFrom(dir, id)
	if raw, err := os.ReadFile(victim); err != nil || string(raw) != string(content) {
		t.Fatal("removing link deleted target")
	}
	if err := os.Symlink(dir, filepath.Join(parent, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := openUploadRoot(filepath.Join(parent, "alias"), false); err == nil {
		t.Fatal("symlink state root accepted")
	}
}
func TestUploadRecoveryValidatesSchemaBeforeExpiryAndKeepsAtomicState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	id := uuid.NewString()
	name, _ := sessionFileName(id)
	for _, raw := range []string{`{}`, `null`, `{"expires_at":"2000-01-01T00:00:00Z"}`} {
		if err := persistUploadSession(dir, id, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := loadUploadSessionFrom(dir, id); err == nil {
			t.Fatal("non-session JSON accepted")
		}
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal("non-session JSON was deleted during expiry check")
		}
	}
	good := persistedUploadSession{ID: id, Owner: "user:fixture", UUID: "node-fixture", Path: "/safe/file", Size: 123, ExpiresAt: time.Now().Add(time.Minute)}
	raw, _ := json.Marshal(good)
	if err := persistUploadSession(dir, id, raw); err != nil {
		t.Fatal(err)
	}
	restored, err := loadUploadSessionFrom(dir, id)
	if err != nil || restored.ID != id || restored.Owner != good.Owner {
		t.Fatal("legitimate upload did not resume", err)
	}
	good.ID = uuid.NewString()
	raw, _ = json.Marshal(good)
	if err = persistUploadSession(dir, id, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = loadUploadSessionFrom(dir, id); err == nil {
		t.Fatal("stored ID mismatch accepted")
	}
	good.ID = id
	good.ExpiresAt = time.Now().Add(-time.Minute)
	raw, _ = json.Marshal(good)
	if err = persistUploadSession(dir, id, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = loadUploadSessionFrom(dir, id); err == nil {
		t.Fatal("expired session accepted")
	}
	if _, err = os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("valid expired state was not cleaned")
	}
}
