package pki

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var generationNameRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// One pointer selects an immutable set of public trust configuration. Issuing
// private keys remain in their original immutable slots; revocations never
// belong to a generation and cannot be rolled back by selecting one.
type generationManifest struct {
	Version int               `json:"version"`
	ID      string            `json:"id"`
	Slot    string            `json:"slot"`
	Files   map[string]string `json:"sha256"`
}
type trustGeneration struct {
	id, dir, slot        string
	registry             *IssuerRegistry
	root, bundle, issuer []byte
}

func readGeneration(pkiDir string) (_ *trustGeneration, resultErr error) {
	raw, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "active_generation"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, markerErr := os.Lstat(filepath.Join(pkiDir, "generation-layout-v1")); markerErr == nil {
				return nil, fmt.Errorf("%w: active PKI generation pointer is missing", ErrInvalidConfig)
			} else if !errors.Is(markerErr, os.ErrNotExist) {
				return nil, markerErr
			}
		}
		return nil, err
	}
	// Once a pointer exists, missing snapshot files mean corruption, never
	// an absent legacy layout. Callers may migrate only a missing pointer.
	defer func() {
		if errors.Is(resultErr, os.ErrNotExist) {
			resultErr = fmt.Errorf("%w: incomplete active PKI generation", ErrInvalidConfig)
		}
	}()
	id := string(raw)
	if len(id) > 0 && id[len(id)-1] == '\n' {
		id = id[:len(id)-1]
	}
	if !generationNameRE.MatchString(id) {
		return nil, fmt.Errorf("%w: invalid PKI generation pointer", ErrInvalidConfig)
	}
	dir := filepath.Join(pkiDir, "generations", id)
	manifestRaw, err := readRegularFileNoSymlink(filepath.Join(dir, "generation.json"))
	if err != nil {
		return nil, err
	}
	var manifest generationManifest
	if json.Unmarshal(manifestRaw, &manifest) != nil || manifest.Version != 1 || manifest.ID != id || !validSlotNameRe.MatchString(manifest.Slot) || len(manifest.Files) != 5 {
		return nil, fmt.Errorf("%w: malformed PKI generation manifest", ErrInvalidConfig)
	}
	data := make(map[string][]byte)
	for _, name := range []string{"root-bundle.crt", "client-ca-bundle.crt", "issuer-registry.json", "issuing.crt", "active_slot"} {
		raw, err := readRegularFileNoSymlink(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(raw)
		if manifest.Files[name] != hex.EncodeToString(digest[:]) {
			return nil, fmt.Errorf("%w: PKI generation integrity failure", ErrInvalidConfig)
		}
		data[name] = raw
	}
	reg, err := loadIssuerRegistry(filepath.Join(dir, "issuer-registry.json"))
	if err != nil {
		return nil, err
	}
	if reg.ActiveSlot != manifest.Slot || string(data["active_slot"]) != manifest.Slot+"\n" {
		return nil, fmt.Errorf("%w: PKI generation slot mismatch", ErrInvalidConfig)
	}
	cert, err := ParseSingleCertificatePEM(data["issuing.crt"])
	if err != nil {
		return nil, err
	}
	rec, ok := reg.Issuers[manifest.Slot]
	if !ok || rec.CertSHA256 != CertDERFingerprint(cert) || rec.CAID != AuthorityID(cert) {
		return nil, fmt.Errorf("%w: generation issuer binding mismatch", ErrInvalidConfig)
	}
	return &trustGeneration{id: id, dir: dir, slot: manifest.Slot, registry: reg, root: data["root-bundle.crt"], bundle: data["client-ca-bundle.crt"], issuer: data["issuing.crt"]}, nil
}
func (g *trustGeneration) config(pkiDir, trustDomain string) AuthorityConfig {
	return AuthorityConfig{TrustDomain: trustDomain, PKIDir: pkiDir, Generation: g.id,
		IssuingCertPath: filepath.Join(g.dir, "issuing.crt"), IssuingKeyPath: filepath.Join(pkiDir, "issuers", g.slot, "issuing.key"),
		ClientCABundlePath: filepath.Join(g.dir, "client-ca-bundle.crt"), IssuerRegistryPath: filepath.Join(g.dir, "issuer-registry.json"), RevocationLedgerPath: filepath.Join(pkiDir, "revocation-ledger.json")}
}

// publishGeneration is called only while both the process mutex and OS lock
// are held. The optional hook provides deterministic fault/crash injection.
func publishGeneration(pkiDir string, reg *IssuerRegistry, root, bundle, issuer []byte, now time.Time, hook func(string) error) (*trustGeneration, error) {
	step := func(name string) error {
		if hook != nil {
			return hook(name)
		}
		return nil
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(nonce[:])
	parent := filepath.Join(pkiDir, "generations")
	dir := filepath.Join(parent, id)
	if err := ensureSecureDir0700(parent); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	if err := step("created"); err != nil {
		return nil, err
	}
	registry, err := json.Marshal(reg)
	if err != nil {
		return nil, err
	}
	manifest := generationManifest{Version: 1, ID: id, Slot: reg.ActiveSlot, Files: make(map[string]string)}
	files := []struct {
		name string
		data []byte
	}{{"root-bundle.crt", root}, {"client-ca-bundle.crt", bundle}, {"issuer-registry.json", registry}, {"issuing.crt", issuer}, {"active_slot", []byte(reg.ActiveSlot + "\n")}}
	for _, f := range files {
		if err := WriteFileAtomic0600(filepath.Join(dir, f.name), f.data); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(f.data)
		manifest.Files[f.name] = hex.EncodeToString(sum[:])
		if err := step(f.name); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	if err := WriteFileAtomic0600(filepath.Join(dir, "generation.json"), raw); err != nil {
		return nil, err
	}
	candidate := &trustGeneration{id: id, dir: dir, slot: reg.ActiveSlot, registry: reg, root: root, bundle: bundle, issuer: issuer}
	// Revoking the currently active signer intentionally disables issuance. The
	// immutable trust snapshot is still publishable to record that revocation.
	if rec := reg.Issuers[reg.ActiveSlot]; rec.Status == IssuingStatusActive {
		if _, err := loadIssuingAuthorityWithRegistry(candidate.config(pkiDir, ""), reg, now); err != nil {
			return nil, err
		}
	} else {
		if _, err := ParseCertificateBundlePEM(root); err != nil {
			return nil, err
		}
		if _, err := ParseCertificateBundlePEM(bundle); err != nil {
			return nil, err
		}
	}
	if err := syncDirectory(dir); err != nil {
		return nil, err
	}
	if err := syncDirectory(parent); err != nil {
		return nil, err
	}
	if err := step("validated"); err != nil {
		return nil, err
	}
	// Once this marker exists, a missing/bad pointer is fail-closed and may
	// never silently resurrect the old mutable layout.
	if err := WriteFileAtomic0600(filepath.Join(pkiDir, "generation-layout-v1"), []byte("1\n")); err != nil {
		return nil, err
	}
	if err := step("before-pointer"); err != nil {
		return nil, err
	}
	if err := WriteFileAtomic0600(filepath.Join(pkiDir, "active_generation"), []byte(id+"\n")); err != nil {
		return nil, err
	}
	if err := step("after-pointer"); err != nil {
		return nil, err
	}
	return candidate, nil
}

func loadDirectoryRegistry(pkiDir string) (*IssuerRegistry, error) {
	g, err := readGeneration(pkiDir)
	if err == nil {
		return cloneRegistry(g.registry), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return loadIssuerRegistry(filepath.Join(pkiDir, "issuer-registry.json"))
}

// migrateLegacyGeneration never modifies old key/certificate/registry files.
// Only a fully validated snapshot becomes authoritative via the new pointer.
func migrateLegacyGeneration(pkiDir string, now time.Time) (*trustGeneration, error) {
	reg, err := loadIssuerRegistry(filepath.Join(pkiDir, "issuer-registry.json"))
	if err != nil {
		return nil, err
	}
	active, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "active_slot"))
	if err != nil {
		return nil, err
	}
	if string(active) != reg.ActiveSlot+"\n" || !validSlotNameRe.MatchString(reg.ActiveSlot) {
		return nil, ErrInvalidConfig
	}
	root, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "roots", "root-bundle.crt"))
	if err != nil {
		return nil, err
	}
	bundle, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "client-ca-bundle.crt"))
	if err != nil {
		return nil, err
	}
	issuer, err := readRegularFileNoSymlink(filepath.Join(pkiDir, "issuers", reg.ActiveSlot, "issuing.crt"))
	if err != nil {
		return nil, err
	}
	return publishGeneration(pkiDir, reg, root, bundle, issuer, now, nil)
}

// Current obtains one complete live trust snapshot. A bad pointer or candidate
// fails closed instead of falling back to the authority loaded at startup.
func (a *IssuingAuthority) Current(now time.Time) (*IssuingAuthority, error) {
	if a == nil {
		return nil, ErrDisabled
	}
	if a.sourceConfig.PKIDir == "" {
		return a, nil
	}
	g, err := readGeneration(a.sourceConfig.PKIDir)
	if err != nil {
		return nil, err
	}
	if g.id == a.sourceConfig.Generation {
		return a, nil
	}
	cfg := g.config(a.sourceConfig.PKIDir, a.sourceConfig.TrustDomain)
	cfg.ForbiddenPublicKey = a.sourceConfig.ForbiddenPublicKey
	current, err := LoadIssuingAuthority(cfg, now)
	if err != nil {
		return nil, err
	}
	current.serialGen = a.serialGen
	return current, nil
}

// Managed reports whether online identity operations have generation-consistent
// configuration and an independently persisted revocation ledger location.
func (a *IssuingAuthority) Managed() bool {
	return a != nil && a.sourceConfig.PKIDir != "" && a.sourceConfig.Generation != "" && a.revocationLedgerPath != ""
}
