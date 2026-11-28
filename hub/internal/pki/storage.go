package pki

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

var validSlotNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SlotInfo summarizes one versioned Issuing CA slot inside a PKI directory.
type SlotInfo struct {
	Slot         string
	KeyPath      string
	CSRPath      string
	CertPath     string
	CAID         string
	SerialNumber string
	NotBefore    time.Time
	NotAfter     time.Time
}

// InitIssuingSlot creates a new versioned Issuing CA slot directory
// (`<pkiDir>/issuers/<slot>/`) with `0700` directory permissions, generates a
// fresh `0600` Ed25519 private key (`issuing.key`) and `0644` CSR (`issuing.csr`),
// and refuses to overwrite any pre-existing key or slot files.
func InitIssuingSlot(pkiDir, slot, commonName string) (*SlotInfo, error) {
	slot = strings.TrimSpace(slot)
	if !validSlotNameRe.MatchString(slot) {
		return nil, fmt.Errorf("%w: invalid slot name %q", ErrInvalidConfig, slot)
	}
	if err := ensureSecureDir0700(pkiDir); err != nil {
		return nil, err
	}
	issuersDir := filepath.Join(pkiDir, "issuers")
	if err := ensureSecureDir0700(issuersDir); err != nil {
		return nil, err
	}
	slotDir := filepath.Join(issuersDir, slot)
	if err := ensureNoSymlinkChain(slotDir); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(slotDir); err == nil {
		return nil, fmt.Errorf("%w: issuing slot %q already exists", ErrFileAlreadyExists, slot)
	}
	if err := ensureSecureDir0700(slotDir); err != nil {
		return nil, err
	}

	keyPEM, csrPEM, err := GenerateIssuingCSR(commonName)
	if err != nil {
		return nil, err
	}
	keyPath := filepath.Join(slotDir, "issuing.key")
	csrPath := filepath.Join(slotDir, "issuing.csr")
	if err := WritePrivateKeyNew0600(keyPath, keyPEM); err != nil {
		return nil, err
	}
	if err := WritePublicFileAtomic(csrPath, csrPEM, false); err != nil {
		return nil, err
	}
	return &SlotInfo{
		Slot:     slot,
		KeyPath:  keyPath,
		CSRPath:  csrPath,
		CertPath: filepath.Join(slotDir, "issuing.crt"),
	}, nil
}

// ActivateIssuingSlot imports a signed Issuing CA certificate into a versioned
// slot (`<pkiDir>/issuers/<slot>/issuing.crt`), verifies `0600` key match and
// full chain validity against `rootBundlePEM`, rebuilds `client-ca-bundle.crt`
// (preserving all non-expired previous slot certificates for rotation overlap),
// and atomically switches `<pkiDir>/active_slot` without overwriting older keys.
func ActivateIssuingSlot(pkiDir, slot string, signedCertPEM, rootBundlePEM []byte, now time.Time) (*SlotInfo, error) {
	slot = strings.TrimSpace(slot)
	if !validSlotNameRe.MatchString(slot) {
		return nil, fmt.Errorf("%w: invalid slot name %q", ErrInvalidConfig, slot)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if err := ensureSecureDir0700(pkiDir); err != nil {
		return nil, err
	}
	rootsDir := filepath.Join(pkiDir, "roots")
	if err := ensureSecureDir0700(rootsDir); err != nil {
		return nil, err
	}

	slotDir := filepath.Join(pkiDir, "issuers", slot)
	keyPath := filepath.Join(slotDir, "issuing.key")
	certPath := filepath.Join(slotDir, "issuing.crt")

	// Refuse overwriting a different certificate inside the same immutable slot.
	if existingCert, err := readRegularFileNoSymlink(certPath); err == nil {
		if !bytes.Equal(bytes.TrimSpace(existingCert), bytes.TrimSpace(signedCertPEM)) {
			return nil, fmt.Errorf("%w: slot %q already has a different issuing.crt", ErrFileAlreadyExists, slot)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if err := WritePublicFileAtomic(certPath, signedCertPEM, true); err != nil {
		return nil, err
	}
	rootBundlePath := filepath.Join(rootsDir, "root-bundle.crt")
	if err := WritePublicFileAtomic(rootBundlePath, rootBundlePEM, true); err != nil {
		return nil, err
	}

	// Build overlap bundle: Root CA(s) + new active Issuing CA + all non-expired
	// previous Issuing CAs so existing 72h Agent leaf certs remain verifiable.
	overlapBundle, err := buildOverlapBundle(pkiDir, rootBundlePEM, slot, signedCertPEM, now)
	if err != nil {
		return nil, err
	}
	bundlePath := filepath.Join(pkiDir, "client-ca-bundle.crt")
	if err := WritePublicFileAtomic(bundlePath, overlapBundle, true); err != nil {
		return nil, err
	}

	// Validate the full AuthorityConfig BEFORE switching active_slot pointer!
	auth, err := LoadIssuingAuthority(AuthorityConfig{
		IssuingCertPath:    certPath,
		IssuingKeyPath:     keyPath,
		ClientCABundlePath: bundlePath,
	}, now)
	if err != nil {
		return nil, fmt.Errorf("slot %q failed pre-activation validation: %w", slot, err)
	}

	activePtrPath := filepath.Join(pkiDir, "active_slot")
	if err := WriteFileAtomic0600(activePtrPath, []byte(slot+"\n")); err != nil {
		return nil, fmt.Errorf("switch active_slot pointer: %w", err)
	}

	return &SlotInfo{
		Slot:         slot,
		KeyPath:      keyPath,
		CSRPath:      filepath.Join(slotDir, "issuing.csr"),
		CertPath:     certPath,
		CAID:         auth.IssuingCAID(),
		SerialNumber: CanonicalSerialHex(auth.IssuingCertificate().SerialNumber),
		NotBefore:    auth.IssuingCertificate().NotBefore.UTC(),
		NotAfter:     auth.IssuingCertificate().NotAfter.UTC(),
	}, nil
}

// ResolvePKIDirConfig resolves a versioned `<pkiDir>` (containing `active_slot`)
// into concrete `AuthorityConfig` file paths.
func ResolvePKIDirConfig(pkiDir, trustDomain string) (AuthorityConfig, error) {
	pkiDir = strings.TrimSpace(pkiDir)
	if pkiDir == "" {
		return AuthorityConfig{}, fmt.Errorf("%w: empty pki directory", ErrInvalidConfig)
	}
	rawSlot, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "active_slot"))
	if err != nil {
		return AuthorityConfig{}, fmt.Errorf("read active_slot in %s: %w", pkiDir, err)
	}
	slot := strings.TrimSpace(string(rawSlot))
	if !validSlotNameRe.MatchString(slot) {
		return AuthorityConfig{}, fmt.Errorf("%w: invalid active_slot %q", ErrInvalidConfig, slot)
	}
	slotDir := filepath.Join(pkiDir, "issuers", slot)
	return AuthorityConfig{
		TrustDomain:        trustDomain,
		IssuingCertPath:    filepath.Join(slotDir, "issuing.crt"),
		IssuingKeyPath:     filepath.Join(slotDir, "issuing.key"),
		ClientCABundlePath: filepath.Join(pkiDir, "client-ca-bundle.crt"),
	}, nil
}

func buildOverlapBundle(pkiDir string, rootBundlePEM []byte, activeSlot string, activeCertPEM []byte, now time.Time) ([]byte, error) {
	roots, err := ParseCertificateBundlePEM(rootBundlePEM)
	if err != nil {
		return nil, fmt.Errorf("invalid root CA bundle: %w", err)
	}
	var out bytes.Buffer
	seenRaw := make(map[string]struct{})
	appendCert := func(c *x509.Certificate) {
		key := string(c.Raw)
		if _, dup := seenRaw[key]; dup {
			return
		}
		seenRaw[key] = struct{}{}
		_ = pem.Encode(&out, &pem.Block{Type: pemTypeCertificate, Bytes: c.Raw})
	}
	for _, r := range roots {
		if !r.IsCA {
			return nil, fmt.Errorf("%w: non-CA certificate found in root bundle", ErrInvalidCAConstraints)
		}
		// Ensure nobody smuggled a Root CA without valid self-signature into root bundle.
		if err := validateRootCACert(r, now); err != nil {
			return nil, fmt.Errorf("root bundle validation failed: %w", err)
		}
		appendCert(r)
	}

	activeCert, err := ParseSingleCertificatePEM(activeCertPEM)
	if err != nil {
		return nil, err
	}
	appendCert(activeCert)

	entries, err := os.ReadDir(filepath.Join(pkiDir, "issuers"))
	if err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() && e.Name() != activeSlot && validSlotNameRe.MatchString(e.Name()) {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			prevPath := filepath.Join(pkiDir, "issuers", name, "issuing.crt")
			raw, rErr := readRegularFileNoSymlink(prevPath)
			if rErr != nil {
				continue
			}
			prevCert, pErr := ParseSingleCertificatePEM(raw)
			if pErr != nil || !prevCert.IsCA {
				continue
			}
			// Keep non-expired previous Issuing CAs in the verification bundle so
			// in-flight 72h leaf certificates survive Issuing CA rotation cleanly.
			if now.Before(prevCert.NotAfter) {
				appendCert(prevCert)
			}
		}
	}
	return out.Bytes(), nil
}

// WritePrivateKeyNew0600 writes a new `0600` private key atomically while
// refusing symlinks and refusing to overwrite an existing key file.
func WritePrivateKeyNew0600(path string, data []byte) error {
	if err := ensureNoSymlinkChain(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%w: %s", ErrFileAlreadyExists, path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeAtomic(path, data, 0o600)
}

// WriteFileAtomic0600 atomically writes a `0600` file with symlink protection,
// file `fsync`, and parent directory `fsync`.
func WriteFileAtomic0600(path string, data []byte) error {
	if err := ensureNoSymlinkChain(path); err != nil {
		return err
	}
	return writeAtomic(path, data, 0o600)
}

// WritePublicFileAtomic atomically writes a non-secret certificate/CSR PEM file
// (`0644`) with symlink protection and directory `fsync`.
func WritePublicFileAtomic(path string, data []byte, allowOverwrite bool) error {
	if err := ensureNoSymlinkChain(path); err != nil {
		return err
	}
	if !allowOverwrite {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%w: %s", ErrFileAlreadyExists, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return writeAtomic(path, data, 0o644)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := ensureSecureDir0700(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pki-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := ensureNoSymlinkChain(path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDirectory(dir)
}

func readPrivateKeyFile0600(path string) ([]byte, error) {
	if err := ensureNoSymlinkChain(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("private key path %s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && (info.Mode().Perm()&0o077) != 0 {
		return nil, fmt.Errorf("%w: %s has mode %04o", ErrInsecureKeyPermissions, path, info.Mode().Perm())
	}
	return os.ReadFile(path)
}

func readRegularFileNoSymlink(path string) ([]byte, error) {
	if err := ensureNoSymlinkChain(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %s is not a regular file", path)
	}
	return os.ReadFile(path)
}

func ensureSecureDir0700(dir string) error {
	if err := ensureNoSymlinkChain(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := ensureNoSymlinkChain(dir); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func ensureNoSymlinkChain(targetPath string) error {
	clean := filepath.Clean(targetPath)
	abs, err := filepath.Abs(clean)
	if err != nil {
		return err
	}
	// Resolve ancestor components starting from the deepest existing ancestor;
	// Note on macOS `/var` -> `/private/var` and `/tmp` -> `/private/tmp`:
	// system root symlinks above temp dirs exist on macOS, so check symlinks
	// strictly on the target file and its immediate PKI parent directories, or
	// evaluate relative to existing OS temp root safely.
	info, err := os.Lstat(abs)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkForbidden, targetPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	parent := filepath.Dir(abs)
	pInfo, pErr := os.Lstat(parent)
	if pErr == nil && (pInfo.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("%w: parent directory %s is a symlink", ErrSymlinkForbidden, parent)
	}
	grandParent := filepath.Dir(parent)
	if grandParent != parent && grandParent != "/tmp" && grandParent != "/var" && grandParent != "/etc" {
		if gpInfo, gpErr := os.Lstat(grandParent); gpErr == nil && (gpInfo.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("%w: ancestor directory %s is a symlink", ErrSymlinkForbidden, grandParent)
		}
	}
	return nil
}

func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
