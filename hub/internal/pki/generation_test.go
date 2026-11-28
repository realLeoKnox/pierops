package pki

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPKIGenerationFaultsNeverMixConfiguration(t *testing.T) {
	for _, failure := range []string{"created", "root-bundle.crt", "client-ca-bundle.crt", "issuer-registry.json", "issuing.crt", "active_slot", "validated", "before-pointer", "after-pointer"} {
		t.Run(failure, func(t *testing.T) {
			now := time.Now().UTC()
			root, dir, _, _ := setupTestPKI(t, now)
			old, err := readGeneration(dir)
			if err != nil {
				t.Fatal(err)
			}
			slot, err := InitIssuingSlot(dir, "next", "Next")
			if err != nil {
				t.Fatal(err)
			}
			csr, _ := os.ReadFile(slot.CSRPath)
			signed, err := SignIssuingCA(root.Certificate, root.PrivateKey, csr, IssueCAOptions{Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if err := WritePublicFileAtomic(slot.CertPath, signed.CertificatePEM, false); err != nil {
				t.Fatal(err)
			}
			cert := signed.Certificate
			reg := cloneRegistry(old.registry)
			r := reg.Issuers[old.slot]
			r.Status = IssuingStatusOverlap
			reg.Issuers[old.slot] = r
			reg.ActiveSlot = "next"
			reg.Issuers["next"] = IssuerRecord{Slot: "next", CAID: AuthorityID(cert), CertSHA256: CertDERFingerprint(cert), Status: IssuingStatusActive, SerialNumber: CanonicalSerialHex(cert.SerialNumber), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter, UpdatedAt: now}
			bundle, err := buildOverlapBundle(dir, root.CertificatePEM, "next", signed.CertificatePEM, reg, now)
			if err != nil {
				t.Fatal(err)
			}
			injected := errors.New("injected generation write failure")
			_, err = publishGeneration(dir, reg, root.CertificatePEM, bundle, signed.CertificatePEM, now, func(step string) error {
				if step == failure {
					return injected
				}
				return nil
			})
			if !errors.Is(err, injected) {
				t.Fatalf("fault not reached: %v", err)
			}
			current, err := readGeneration(dir)
			if err != nil {
				t.Fatal(err)
			}
			if failure == "after-pointer" {
				if current.slot != "next" || current.registry.ActiveSlot != "next" || !bytes.Equal(current.bundle, bundle) || !bytes.Equal(current.issuer, signed.CertificatePEM) {
					t.Fatal("post-switch state mixed")
				}
			} else if current.id != old.id || current.slot != old.slot || !bytes.Equal(current.bundle, old.bundle) || !bytes.Equal(current.issuer, old.issuer) {
				t.Fatal("failed candidate changed active configuration")
			}
			cfg, err := ResolvePKIDirConfig(dir, DefaultTrustDomain)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := LoadIssuingAuthority(cfg, now); err != nil {
				t.Fatalf("active snapshot invalid: %v", err)
			}
		})
	}
}

func TestPKILegacyMigrationPreservesOriginalKeysAndTrust(t *testing.T) {
	now := time.Now().UTC()
	_, source, _, _ := setupTestPKI(t, now)
	g, err := readGeneration(source)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "legacy")
	if err := ensureSecureDir0700(filepath.Join(dir, "issuers", g.slot)); err != nil {
		t.Fatal(err)
	}
	key, _ := os.ReadFile(filepath.Join(source, "issuers", g.slot, "issuing.key"))
	if err := WritePrivateKeyNew0600(filepath.Join(dir, "issuers", g.slot, "issuing.key"), key); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"active_slot": []byte(g.slot + "\n"), "roots/root-bundle.crt": g.root, "client-ca-bundle.crt": g.bundle, "issuers/" + g.slot + "/issuing.crt": g.issuer} {
		if err := WriteFileAtomic0600(filepath.Join(dir, name), data); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveIssuerRegistry(filepath.Join(dir, "issuer-registry.json"), g.registry); err != nil {
		t.Fatal(err)
	}
	cfg, err := ResolvePKIDirConfig(dir, DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Generation == "" {
		t.Fatal("legacy layout was not migrated")
	}
	for name, want := range map[string][]byte{"active_slot": []byte(g.slot + "\n"), "client-ca-bundle.crt": g.bundle, "issuers/" + g.slot + "/issuing.key": key} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("migration modified original CA material")
		}
	}
	if _, err := LoadIssuingAuthority(cfg, now); err != nil {
		t.Fatal(err)
	}

	active, err := readGeneration(dir)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(active.dir, "generation.json")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	if _, err = ResolvePKIDirConfig(dir, DefaultTrustDomain); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("incomplete active generation migrated from stale legacy files: %v", err)
	}
	if err = WriteFileAtomic0600(manifestPath, manifest); err != nil {
		t.Fatal(err)
	}
	// A lost pointer must not resurrect the still-present legacy files.
	if err := os.Remove(filepath.Join(dir, "active_generation")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePKIDirConfig(dir, DefaultTrustDomain); err == nil {
		t.Fatal("missing generation pointer downgraded to legacy")
	}
}
func TestPKIGenerationLockSerializesIndependentDescriptors(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockPKIDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		release, err := lockPKIDirectory(dir)
		if err == nil {
			close(entered)
			release()
		}
	}()
	select {
	case <-entered:
		t.Fatal("exclusive lock bypassed")
	case <-time.After(30 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lock did not release")
	}
	select {
	case <-entered:
	default:
		t.Fatal("second lock failed")
	}
}
