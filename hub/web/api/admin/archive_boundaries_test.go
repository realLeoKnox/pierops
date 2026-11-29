package admin

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestThemeArchiveRejectsTraversalAndLinksBeforeExtraction(t *testing.T) {
	for _, name := range []string{"../escape", "/absolute", "dist/../../escape", "dir\\escape", "."} {
		f := &zip.File{FileHeader: zip.FileHeader{Name: name}}
		f.SetMode(0644)
		if err := validateThemeArchive([]*zip.File{f}); err == nil {
			t.Fatal("unsafe theme path accepted", name)
		}
	}
	link := &zip.File{FileHeader: zip.FileHeader{Name: "link"}}
	link.SetMode(os.ModeSymlink | 0777)
	if err := validateThemeArchive([]*zip.File{link}); err == nil {
		t.Fatal("theme link accepted")
	}
}
func TestBackupWhitelistDoesNotCopyFileOrDirectoryLinks(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(data, "theme"), 0700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(secret, []byte("test-only outside content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(data, "theme", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(data, "plugin")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "theme", "normal.txt"), []byte("public theme content"), 0644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "backup")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	if err := copyWhitelistedFilesFrom(data, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "theme", "link")); !os.IsNotExist(err) {
		t.Fatal("backup followed a file link")
	}
	if _, err := os.Stat(filepath.Join(out, "plugin")); !os.IsNotExist(err) {
		t.Fatal("backup followed a directory link")
	}
	if _, err := os.Stat(filepath.Join(out, "theme", "normal.txt")); err != nil {
		t.Fatal("normal backup content lost", err)
	}
	if err := copyFile(filepath.Join(data, "theme", "link"), filepath.Join(out, "direct")); err == nil {
		t.Fatal("direct copy followed source link")
	}
}
