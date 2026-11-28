package enrollment

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// All identity IO is relative to a pinned directory descriptor. No secret is
// opened through an unchecked absolute path or written through a symlink.
type identityStore struct {
	root    *os.Root
	release func()
	hook    func(string) error
}

var identityGenerationRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func openIdentityStore(path string) (*identityStore, error) {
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
			return nil, errors.New("symlink in identity path")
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
				return nil, errors.New("invalid identity directory")
			}
			if e = checkOwner(info); e != nil {
				return nil, e
			}
			if info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
				return nil, errors.New("identity ancestor is writable by other users")
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	if err := os.MkdirAll(canonical, 0700); err != nil {
		return nil, err
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("identity directory must have mode 0700")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	release, err := lockStore(root)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &identityStore{root: root, release: release}, nil
}
func (s *identityStore) close() { s.release(); s.root.Close() }
func (s *identityStore) read(name string) ([]byte, error) {
	// Reject symlinks in every relative component; all directories are inside
	// the private pinned root and cannot be replaced by other users.
	for p := name; p != "."; p = filepath.Dir(p) {
		info, e := s.root.Lstat(p)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("symlink in identity store")
		}
		if e = checkOwner(info); e != nil {
			return nil, e
		}
		if info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("insecure identity file permissions")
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
	if !info.Mode().IsRegular() || info.Size() > maxResponseBytes {
		return nil, errors.New("invalid identity file")
	}
	if err := checkOwner(info); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, maxResponseBytes+1))
}
func (s *identityStore) syncDir(name string) error {
	f, err := s.root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (s *identityStore) write(name string, data []byte) error {
	if info, e := s.root.Lstat(name); e == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("invalid identity destination")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	nonce, err := randomHex(16)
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
	if err = s.root.Rename(tmp, name); err != nil {
		return err
	}
	return s.syncDir(filepath.Dir(name))
}
func (s *identityStore) key() (ed25519.PrivateKey, error) {
	raw, err := s.read("node.key")
	if errors.Is(err, os.ErrNotExist) {
		_, key, e := ed25519.GenerateKey(nil)
		if e != nil {
			return nil, e
		}
		der, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return nil, e
		}
		raw = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		if e = s.write("node.key", raw); e != nil {
			return nil, e
		}
	} else if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("malformed node key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("node key must be Ed25519")
	}
	return key, nil
}

type identityManifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"sha256"`
}

func (s *identityStore) step(name string) error {
	if s.hook != nil {
		return s.hook(name)
	}
	return nil
}
func (s *identityStore) stage(res *enrollResponse, p *pendingState, key ed25519.PrivateKey, metadata *PersistedIdentity) (string, error) {
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	if info, e := s.root.Lstat("generations"); e == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0) {
		return "", errors.New("invalid generations directory")
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	if err = s.root.Mkdir("generations", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	dir := filepath.Join("generations", id)
	if err = s.root.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	meta, err := json.Marshal(metadata)
	if err != nil {
		return "", err
	}
	manifest := identityManifest{Version: 1, Files: map[string]string{}}
	files := map[string][]byte{"node.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), "certificate.crt": []byte(res.CertificatePEM), "chain.crt": []byte(res.ChainPEM), "client-ca-roots.crt": []byte(p.ClientCARootsPEM), "identity.json": meta}
	if err = s.step("created"); err != nil {
		return "", err
	}
	for _, name := range []string{"node.key", "certificate.crt", "chain.crt", "client-ca-roots.crt", "identity.json"} {
		data := files[name]
		if err = s.write(filepath.Join(dir, name), data); err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		manifest.Files[name] = hex.EncodeToString(sum[:])
		if err = s.step(name); err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	if err = s.write(filepath.Join(dir, "generation.json"), raw); err != nil {
		return "", err
	}
	if err = s.syncDir(dir); err != nil {
		return "", err
	}
	if err = s.syncDir("generations"); err != nil {
		return "", err
	}
	if _, _, _, err = s.loadGeneration(id); err != nil {
		return "", err
	}
	return id, nil
}

func (s *identityStore) activate(res *enrollResponse, p *pendingState, key ed25519.PrivateKey, metadata *PersistedIdentity) error {
	id, err := s.stage(res, p, key, metadata)
	if err != nil {
		return err
	}
	return s.commitGeneration(id)
}
func (s *identityStore) commitGeneration(id string) error {
	if _, _, _, err := s.loadGeneration(id); err != nil {
		return err
	}
	if err := s.write("identity-layout-v1", []byte("1\n")); err != nil {
		return err
	}
	if err := s.step("before-pointer"); err != nil {
		return err
	}
	if err := s.write("active_generation", []byte(id+"\n")); err != nil {
		return err
	}
	return s.step("after-pointer")
}

// ActiveIdentityPaths reads exactly one complete generation. Enrollment itself
// never replaces this pointer when an active or legacy identity already exists.
func (s *identityStore) active() (bool, error) {
	if raw, err := s.read("active_generation"); err == nil {
		if !identityGenerationRE.MatchString(strings.TrimSuffix(string(raw), "\n")) {
			return true, errors.New("corrupted active identity pointer")
		}
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	if _, err := s.root.Lstat("identity-layout-v1"); err == nil {
		raw, e := s.read("pending_enrollment.json")
		var p pendingState
		if e != nil || json.Unmarshal(raw, &p) != nil || p.Phase != "response_received" || p.Response == nil {
			return true, errors.New("active identity pointer missing; administrator recovery required")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	for _, name := range []string{"identity.json", "certificate.crt", "chain.crt"} {
		if _, err := s.root.Lstat(name); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return true, err
		}
	}
	return false, nil
}

func (s *identityStore) loadGeneration(id string) (*PersistedIdentity, tls.Certificate, []byte, error) {
	var empty tls.Certificate
	if !identityGenerationRE.MatchString(id) {
		return nil, empty, nil, errors.New("invalid identity generation")
	}
	dir := filepath.Join("generations", id)
	manifestRaw, err := s.read(filepath.Join(dir, "generation.json"))
	if err != nil {
		return nil, empty, nil, err
	}
	var manifest identityManifest
	if json.Unmarshal(manifestRaw, &manifest) != nil || manifest.Version != 1 || len(manifest.Files) != 5 {
		return nil, empty, nil, errors.New("invalid identity manifest")
	}
	files := map[string][]byte{}
	for _, name := range []string{"node.key", "certificate.crt", "chain.crt", "client-ca-roots.crt", "identity.json"} {
		data, e := s.read(filepath.Join(dir, name))
		if e != nil {
			return nil, empty, nil, e
		}
		sum := sha256.Sum256(data)
		if manifest.Files[name] != hex.EncodeToString(sum[:]) {
			return nil, empty, nil, errors.New("identity generation digest mismatch")
		}
		files[name] = data
	}
	var identity PersistedIdentity
	if json.Unmarshal(files["identity.json"], &identity) != nil {
		return nil, empty, nil, errors.New("invalid identity metadata")
	}
	pair, err := tls.X509KeyPair(files["chain.crt"], files["node.key"])
	if err != nil {
		return nil, empty, nil, errors.New("identity key/chain mismatch")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, empty, nil, err
	}
	rawLeaf, err := parseEnrollmentCertificates(string(files["certificate.crt"]))
	if err != nil || len(rawLeaf) != 1 || !leaf.Equal(rawLeaf[0]) || fmt.Sprintf("%032x", leaf.SerialNumber) != identity.SerialNumber {
		return nil, empty, nil, errors.New("identity certificate binding mismatch")
	}
	pair.Leaf = leaf
	return &identity, pair, files["client-ca-roots.crt"], nil
}

// LoadIdentity reads the certificate and key from one immutable, integrity
// checked generation. It does not add ClientAuth roots to HTTPS trust pools.
func LoadIdentity(dir string) (*PersistedIdentity, tls.Certificate, []byte, error) {
	store, err := openIdentityStore(dir)
	if err != nil {
		return nil, tls.Certificate{}, nil, err
	}
	defer store.close()
	pointer, err := store.read("active_generation")
	if err != nil {
		return nil, tls.Certificate{}, nil, err
	}
	return store.loadGeneration(strings.TrimSuffix(string(pointer), "\n"))
}
