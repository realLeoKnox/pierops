package machine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrIntegrity = errors.New("machine authentication state integrity rejected")

// Stored outside SQLite and PKI generations. A node which has reached mTLS
// never returns to legacy, even after restoration of an older SQLite backup.
type fenceEntry struct {
	Sequence  uint64    `json:"sequence"`
	Mode      string    `json:"mode"`
	UpdatedAt time.Time `json:"updated_at"`
}
type retirementEntry struct {
	NodeUUID  string    `json:"node_uuid"`
	OldSerial string    `json:"old_serial"`
	NewSerial string    `json:"new_serial"`
	RequestID string    `json:"request_id"`
	Deadline  time.Time `json:"deadline"`
}

type fenceDocument struct {
	Retiring map[string]retirementEntry `json:"retiring,omitempty"`
	Version  int                        `json:"version"`
	Sequence uint64                     `json:"sequence"`
	Nodes    map[string]fenceEntry      `json:"nodes"`
}
type fenceStore struct{ root *os.Root }

func openFence(dir string) (*fenceStore, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	// Use the PKI directory's secure-write path checks indirectly for creation
	// only after checking canonical ancestors, then pin all actual IO to Root.
	for path := abs; ; path = filepath.Dir(path) {
		info, e := os.Lstat(path)
		if e == nil {
			if info.Mode()&os.ModeSymlink != 0 && path != "/var" && path != "/tmp" {
				return nil, ErrIntegrity
			}
			if !owned(info) || (!info.IsDir() && info.Mode()&os.ModeSymlink == 0) {
				return nil, ErrIntegrity
			}
			if info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 && info.Mode()&os.ModeSymlink == 0 {
				return nil, ErrIntegrity
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	store := &fenceStore{root: root}
	info, err := root.Stat(".")
	if err != nil || info.Mode().Perm()&0077 != 0 || !owned(info) {
		root.Close()
		return nil, ErrIntegrity
	}
	release, err := lockFile(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	defer release()
	if _, err = store.read(); errors.Is(err, os.ErrNotExist) {
		if _, e := root.Lstat("layout-v1"); e == nil {
			root.Close()
			return nil, ErrIntegrity
		} else if !errors.Is(e, os.ErrNotExist) {
			root.Close()
			return nil, e
		}
		// Marker first: interrupted initialization is fail-closed, not a silent
		// empty fence when an operator expected an existing durable ledger.
		if err = store.write("layout-v1", []byte("1\n")); err != nil {
			root.Close()
			return nil, err
		}
		if err = store.save(&fenceDocument{Version: 1, Nodes: map[string]fenceEntry{}}); err != nil {
			root.Close()
			return nil, err
		}
	} else if err != nil {
		root.Close()
		return nil, err
	}
	return store, nil
}
func (s *fenceStore) readFile(name string) ([]byte, error) {
	file, err := s.root.OpenFile(name, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !owned(info) || info.Size() > 8*1024*1024 {
		return nil, ErrIntegrity
	}
	return io.ReadAll(io.LimitReader(file, 8*1024*1024+1))
}
func (s *fenceStore) read() (*fenceDocument, error) {
	raw, err := s.readFile("auth-fence.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, ErrIntegrity
	}
	var doc fenceDocument
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&doc) != nil || doc.Version != 1 || doc.Nodes == nil {
		return nil, ErrIntegrity
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, ErrIntegrity
	}
	if doc.Retiring == nil {
		doc.Retiring = make(map[string]retirementEntry)
	}
	for serial, entry := range doc.Retiring {
		if serial == "" || entry.OldSerial != serial || entry.NewSerial == "" || entry.NodeUUID == "" || entry.RequestID == "" || entry.Deadline.IsZero() {
			return nil, ErrIntegrity
		}
	}
	for node, entry := range doc.Nodes {
		if node == "" || entry.Sequence == 0 || entry.Sequence > doc.Sequence || (entry.Mode != ModeMTLSOnly && entry.Mode != ModeSuspended && entry.Mode != ModeRevoked) {
			return nil, ErrIntegrity
		}
	}
	return &doc, nil
}
func (s *fenceStore) write(name string, raw []byte) error {
	if info, err := s.root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || !owned(info) || info.Mode().Perm()&0077 != 0 {
			return ErrIntegrity
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".tmp-" + hex.EncodeToString(nonce[:])
	file, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY|noFollow, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(tmp)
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
	if err = s.root.Rename(tmp, name); err != nil {
		return err
	}
	dir, err := s.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (s *fenceStore) save(doc *fenceDocument) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(raw) > 8*1024*1024 {
		return ErrIntegrity
	}
	return s.write("auth-fence.json", raw)
}
