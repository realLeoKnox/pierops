package pki

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	IssuingStatusActive  = "active"
	IssuingStatusOverlap = "overlap"
	IssuingStatusRetired = "retired"
	IssuingStatusRevoked = "revoked"
)

var (
	validSlotNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	slotActivationMu sync.Mutex
)

// SlotInfo summarizes one versioned Issuing CA slot inside a PKI directory.
type SlotInfo struct {
	Slot         string
	KeyPath      string
	CSRPath      string
	CertPath     string
	CAID         string
	SerialNumber string
	CertSHA256   string
	Status       string
	NotBefore    time.Time
	NotAfter     time.Time
}

// IssuerRecord tracks the lifecycle state of an Issuing CA slot inside
// `<pkiDir>/issuer-registry.json` (`active`, `overlap`, `retired`, `revoked`).
type IssuerRecord struct {
	Slot         string    `json:"slot"`
	CAID         string    `json:"ca_id"`
	SerialNumber string    `json:"serial_number"`
	CertSHA256   string    `json:"cert_sha256"`
	Status       string    `json:"status"`
	NotBefore    time.Time `json:"not_before"`
	NotAfter     time.Time `json:"not_after"`
	UpdatedAt    time.Time `json:"updated_at"`
	Reason       string    `json:"reason,omitempty"`
}

// IssuerRegistry persists allowlisted and revoked Issuing CA slots.
type IssuerRegistry struct {
	Version    int                     `json:"version"`
	ActiveSlot string                  `json:"active_slot"`
	Issuers    map[string]IssuerRecord `json:"issuers"`
}

func newIssuerRegistry() *IssuerRegistry {
	return &IssuerRegistry{
		Version: 1,
		Issuers: make(map[string]IssuerRecord),
	}
}

func loadIssuerRegistry(path string) (*IssuerRegistry, error) {
	if err := ensureNoSymlinkChain(path); err != nil {
		return nil, err
	}
	raw, _, err := openRegularNoFollow(path, 1024*1024)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	var reg IssuerRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		return nil, fmt.Errorf("malformed issuer registry %s: %w", path, err)
	}
	if reg.Issuers == nil {
		reg.Issuers = make(map[string]IssuerRecord)
	}
	return &reg, nil
}

func saveIssuerRegistry(path string, reg *IssuerRegistry) error {
	raw, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic0600(path, raw)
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

// ActivateIssuingSlot transactionally validates and activates a signed Issuing CA
// slot. All cryptographic, key-match, bundle, and revocation-status checks run
// against an immutable per-slot bundle BEFORE touching `active_slot`,
// `client-ca-bundle.crt`, or `issuer-registry.json`, so any mid-flight failure
// leaves the previously active CA configuration completely intact.
func ActivateIssuingSlot(pkiDir, slot string, signedCertPEM, rootBundlePEM []byte, now time.Time) (*SlotInfo, error) {
	slotActivationMu.Lock()
	defer slotActivationMu.Unlock()

	slot = strings.TrimSpace(slot)
	if !validSlotNameRe.MatchString(slot) {
		return nil, fmt.Errorf("%w: invalid slot name %q", ErrInvalidConfig, slot)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	if err := ensureSecureDir0700(pkiDir); err != nil {
		return nil, err
	}
	rootsDir := filepath.Join(pkiDir, "roots")
	if err := ensureSecureDir0700(rootsDir); err != nil {
		return nil, err
	}
	bundlesDir := filepath.Join(pkiDir, "bundles")
	if err := ensureSecureDir0700(bundlesDir); err != nil {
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

	signedCert, err := ParseSingleCertificatePEM(signedCertPEM)
	if err != nil {
		return nil, fmt.Errorf("parse signed issuing cert: %w", err)
	}
	caID := AuthorityID(signedCert)
	certFP := CertDERFingerprint(signedCert)

	regPath := filepath.Join(pkiDir, "issuer-registry.json")
	reg, regErr := loadIssuerRegistry(regPath)
	if regErr != nil {
		if !errors.Is(regErr, os.ErrNotExist) {
			return nil, regErr
		}
		reg = newIssuerRegistry()
	}
	if prevRec, exists := reg.Issuers[slot]; exists && prevRec.Status == IssuingStatusRevoked {
		return nil, fmt.Errorf("%w: slot %q is permanently revoked", ErrIssuerRevoked, slot)
	}
	for _, rec := range reg.Issuers {
		if rec.Status == IssuingStatusRevoked && (rec.CertSHA256 == certFP || rec.CAID == caID) {
			return nil, fmt.Errorf("%w: issuing CA %s is permanently revoked", ErrIssuerRevoked, caID)
		}
	}
	ledgerPath := filepath.Join(pkiDir, "revocation-ledger.json")
	if ledger, lErr := loadRevocationLedger(ledgerPath); lErr == nil && ledger != nil {
		if _, rev := ledger.RevokedIssuers[caID]; rev {
			return nil, fmt.Errorf("%w: issuing CA %s is revoked in revocation ledger", ErrIssuerRevoked, caID)
		}
	} else if lErr != nil && !errors.Is(lErr, os.ErrNotExist) {
		return nil, lErr
	}

	// Stage candidate registry and immutable slot bundle BEFORE touching active state.
	candidateReg := cloneRegistry(reg)
	for sName, rec := range candidateReg.Issuers {
		if sName == slot {
			continue
		}
		if rec.Status == IssuingStatusActive {
			if now.Before(rec.NotAfter) {
				rec.Status = IssuingStatusOverlap
			} else {
				rec.Status = IssuingStatusRetired
			}
			rec.UpdatedAt = now
			candidateReg.Issuers[sName] = rec
		} else if rec.Status == IssuingStatusOverlap && !now.Before(rec.NotAfter) {
			rec.Status = IssuingStatusRetired
			rec.UpdatedAt = now
			candidateReg.Issuers[sName] = rec
		}
	}
	candidateReg.ActiveSlot = slot
	candidateReg.Issuers[slot] = IssuerRecord{
		Slot:         slot,
		CAID:         caID,
		SerialNumber: CanonicalSerialHex(signedCert.SerialNumber),
		CertSHA256:   certFP,
		Status:       IssuingStatusActive,
		NotBefore:    signedCert.NotBefore.UTC(),
		NotAfter:     signedCert.NotAfter.UTC(),
		UpdatedAt:    now,
	}

	// Build immutable slot bundle in memory and pre-validate BEFORE modifying active_slot or client-ca-bundle.crt.
	overlapBundle, err := buildOverlapBundle(pkiDir, rootBundlePEM, slot, signedCertPEM, candidateReg, now)
	if err != nil {
		return nil, err
	}

	// Write immutable slot files (`issuing.crt` and `bundles/<slot>.bundle.crt`) first;
	// if any error occurs here, the previous active slot and `client-ca-bundle.crt` are untouched.
	if err := WritePublicFileAtomic(certPath, signedCertPEM, true); err != nil {
		return nil, err
	}
	slotBundlePath := filepath.Join(bundlesDir, slot+".bundle.crt")
	if err := WritePublicFileAtomic(slotBundlePath, overlapBundle, true); err != nil {
		return nil, err
	}

	// Pre-validate full AuthorityConfig against the staged immutable slot bundle!
	auth, err := loadIssuingAuthorityWithRegistry(AuthorityConfig{
		IssuingCertPath:      certPath,
		IssuingKeyPath:       keyPath,
		ClientCABundlePath:   slotBundlePath,
		RevocationLedgerPath: ledgerPath,
	}, candidateReg, now)
	if err != nil {
		return nil, fmt.Errorf("slot %q failed pre-activation validation: %w", slot, err)
	}

	// Commit phase: update root bundle, registry, active bundle, and atomic active_slot pointer.
	rootBundlePath := filepath.Join(rootsDir, "root-bundle.crt")
	if err := WritePublicFileAtomic(rootBundlePath, rootBundlePEM, true); err != nil {
		return nil, err
	}
	if err := saveIssuerRegistry(regPath, candidateReg); err != nil {
		return nil, err
	}
	bundlePath := filepath.Join(pkiDir, "client-ca-bundle.crt")
	if err := WritePublicFileAtomic(bundlePath, overlapBundle, true); err != nil {
		return nil, err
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
		CertSHA256:   certFP,
		Status:       IssuingStatusActive,
		NotBefore:    auth.IssuingCertificate().NotBefore.UTC(),
		NotAfter:     auth.IssuingCertificate().NotAfter.UTC(),
	}, nil
}

// RetireIssuingSlot transitions a non-active (e.g. `overlap`) Issuing CA slot to
// `retired` and rebuilds `client-ca-bundle.crt` so leaf certificates issued by
// that CA are no longer accepted even if the client presents the intermediate cert.
func RetireIssuingSlot(pkiDir, slot, reason string, now time.Time) error {
	return transitionIssuingSlot(pkiDir, slot, IssuingStatusRetired, reason, now)
}

// RevokeIssuingSlot permanently marks an Issuing CA slot `revoked`, records its
// `CAID` in the external `revocation-ledger.json`, and removes it from
// `client-ca-bundle.crt`.
func RevokeIssuingSlot(pkiDir, slot, reason string, now time.Time) error {
	return transitionIssuingSlot(pkiDir, slot, IssuingStatusRevoked, reason, now)
}

func transitionIssuingSlot(pkiDir, slot, targetStatus, reason string, now time.Time) error {
	slotActivationMu.Lock()
	defer slotActivationMu.Unlock()

	slot = strings.TrimSpace(slot)
	if !validSlotNameRe.MatchString(slot) {
		return fmt.Errorf("%w: invalid slot name %q", ErrInvalidConfig, slot)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	regPath := filepath.Join(pkiDir, "issuer-registry.json")
	reg, err := loadIssuerRegistry(regPath)
	if err != nil {
		return err
	}
	rec, ok := reg.Issuers[slot]
	if !ok {
		return fmt.Errorf("%w: slot %q not found in issuer registry", ErrInvalidConfig, slot)
	}
	if targetStatus == IssuingStatusRetired && reg.ActiveSlot == slot {
		return fmt.Errorf("%w: cannot retire currently active slot %q before activating a replacement", ErrInvalidConfig, slot)
	}

	rec.Status = targetStatus
	rec.UpdatedAt = now
	if strings.TrimSpace(reason) != "" {
		rec.Reason = strings.TrimSpace(reason)
	}
	reg.Issuers[slot] = rec

	if targetStatus == IssuingStatusRevoked {
		ledgerPath := filepath.Join(pkiDir, "revocation-ledger.json")
		ledger, lErr := loadRevocationLedger(ledgerPath)
		if lErr != nil {
			if !errors.Is(lErr, os.ErrNotExist) {
				return lErr
			}
			ledger = newEmptyLedger()
		}
		ledger.LastSeq++
		ledger.UpdatedAt = now
		ledger.RevokedIssuers[rec.CAID] = RevokedEntry{
			RevokedAt: now,
			Reason:    rec.Reason,
		}
		if err := saveRevocationLedger(ledgerPath, ledger); err != nil {
			return err
		}
	}

	if err := saveIssuerRegistry(regPath, reg); err != nil {
		return err
	}

	// Rebuild `client-ca-bundle.crt` excluding retired/revoked issuers.
	rootBundlePath := filepath.Join(pkiDir, "roots", "root-bundle.crt")
	rootPEM, err := readRegularFileNoSymlink(rootBundlePath)
	if err != nil {
		return err
	}
	activeCertPath := filepath.Join(pkiDir, "issuers", reg.ActiveSlot, "issuing.crt")
	activeCertPEM, err := readRegularFileNoSymlink(activeCertPath)
	if err != nil {
		return err
	}
	var activeForBundle []byte
	if activeRec, ok := reg.Issuers[reg.ActiveSlot]; ok && activeRec.Status == IssuingStatusActive {
		activeForBundle = activeCertPEM
	}
	newBundle, err := buildOverlapBundle(pkiDir, rootPEM, reg.ActiveSlot, activeForBundle, reg, now)
	if err != nil {
		return err
	}
	return WritePublicFileAtomic(filepath.Join(pkiDir, "client-ca-bundle.crt"), newBundle, true)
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
		TrustDomain:          trustDomain,
		IssuingCertPath:      filepath.Join(slotDir, "issuing.crt"),
		IssuingKeyPath:       filepath.Join(slotDir, "issuing.key"),
		ClientCABundlePath:   filepath.Join(pkiDir, "client-ca-bundle.crt"),
		IssuerRegistryPath:   filepath.Join(pkiDir, "issuer-registry.json"),
		RevocationLedgerPath: filepath.Join(pkiDir, "revocation-ledger.json"),
	}, nil
}

func cloneRegistry(reg *IssuerRegistry) *IssuerRegistry {
	out := newIssuerRegistry()
	if reg == nil {
		return out
	}
	out.Version = reg.Version
	out.ActiveSlot = reg.ActiveSlot
	for k, v := range reg.Issuers {
		out.Issuers[k] = v
	}
	return out
}

func buildOverlapBundle(pkiDir string, rootBundlePEM []byte, activeSlot string, activeCertPEM []byte, reg *IssuerRegistry, now time.Time) ([]byte, error) {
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
		if err := validateRootCACert(r, now); err != nil {
			return nil, fmt.Errorf("root bundle validation failed: %w", err)
		}
		appendCert(r)
	}

	if len(bytes.TrimSpace(activeCertPEM)) > 0 {
		activeCert, err := ParseSingleCertificatePEM(activeCertPEM)
		if err != nil {
			return nil, err
		}
		appendCert(activeCert)
	}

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
			if reg != nil {
				if rec, ok := reg.Issuers[name]; ok {
					if rec.Status == IssuingStatusRetired || rec.Status == IssuingStatusRevoked {
						continue
					}
				}
			}
			prevPath := filepath.Join(pkiDir, "issuers", name, "issuing.crt")
			raw, rErr := readRegularFileNoSymlink(prevPath)
			if rErr != nil {
				continue
			}
			prevCert, pErr := ParseSingleCertificatePEM(raw)
			if pErr != nil || !prevCert.IsCA {
				continue
			}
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
	raw, info, err := openRegularNoFollow(path, MaxCSRBytes)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && (info.Mode().Perm()&0o077) != 0 {
		return nil, fmt.Errorf("%w: %s has mode %04o", ErrInsecureKeyPermissions, path, info.Mode().Perm())
	}
	return raw, nil
}

func readRegularFileNoSymlink(path string) ([]byte, error) {
	if err := ensureNoSymlinkChain(path); err != nil {
		return nil, err
	}
	raw, _, err := openRegularNoFollow(path, MaxCertPEMBytes*8)
	return raw, err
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

// ensureNoSymlinkChain walks every existing ancestor component of `targetPath`
// from the trusted filesystem root (allowing only immutable OS temp/var links
// on macOS) down to the target itself, checking `os.Lstat` and ownership.
func ensureNoSymlinkChain(targetPath string) error {
	clean := filepath.Clean(targetPath)
	abs, err := filepath.Abs(clean)
	if err != nil {
		return err
	}

	// Determine immutable OS root prefix (e.g. macOS `/var` -> `/private/var`).
	skipPrefix := ""
	if runtime.GOOS == "darwin" {
		for _, osRoot := range []string{"/var", "/tmp", "/etc"} {
			if abs == osRoot || strings.HasPrefix(abs, osRoot+"/") {
				skipPrefix = osRoot
				break
			}
		}
	}

	vol := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, vol)
	parts := strings.Split(strings.TrimPrefix(rest, string(filepath.Separator)), string(filepath.Separator))
	cur := vol + string(filepath.Separator)

	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if skipPrefix != "" && cur == skipPrefix {
			continue
		}
		info, lErr := os.Lstat(cur)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				continue
			}
			return lErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkForbidden, cur)
		}
		if info.IsDir() {
			if err := verifyFileOwnership(info, cur); err != nil {
				return err
			}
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
