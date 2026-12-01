//go:build unix

package provisioning

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func TestTrustOfflineCrossKeyLifecycleAndRollback(t *testing.T) {
	s, base, opts, _ := fenceFixture(t)
	ctx := context.Background()
	a := s.signer.key.Public().(ed25519.PublicKey)
	first, err := s.Publish(ctx, configTestNode, "owner", "before-rotation", configAt(0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateTrust(ctx, v2.ConfigTrustPolicy{}, 0); err == nil {
		t.Fatal("online scope changed trust")
	}
	s.CloseFence()
	admin, err := OpenTrustAdministrator(base.db, base.signer, base.clock, opts, a)
	if err != nil {
		t.Fatal(err)
	}
	prohibited := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{93}, 32)).Public().(ed25519.PublicKey)
	if err = admin.SetKeyInventory(func() ([]ed25519.PublicKey, error) { return []ed25519.PublicKey{prohibited}, nil }); err != nil {
		t.Fatal(err)
	}
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{92}, 32))
	bp := b.Public().(ed25519.PublicKey)
	if _, err = admin.PlanTrust(ctx, prohibited, 0, "overlap", "purpose-conflict"); err == nil {
		t.Fatal("purpose collision allowed")
	}
	plan, err := admin.PlanTrust(ctx, bp, 0, "retired", "rotate offline")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := admin.UpdateTrust(ctx, plan, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.Pinned(configTestNode, 1, v2.ConfigEnvelopeDigest(first.Signed)) {
		t.Fatal("missing independent archive pin")
	}
	if _, err = admin.Publish(ctx, configTestNode, "owner", "admin-cannot-publish", configAt(1)); err == nil {
		t.Fatal("admin scope published")
	}
	if _, err = admin.UpdateTrust(ctx, plan, 0); err == nil {
		t.Fatal("old generation accepted")
	}
	if _, err = base.Current(ctx, configTestNode); err == nil {
		t.Fatal("unfenced bypass")
	}
	retire, err := admin.PlanTrustState(ctx, policy.RootKeyID, "revoked", 1, "compromise response")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = admin.UpdateTrust(ctx, retire, 1); err != nil {
		t.Fatal(err)
	}
	admin.CloseFence()
	// Reopen with B and the fixed A-domain; A private material is not needed.
	signer, _ := NewSigner(b)
	signer.rootID = v2.ConfigSigningKeyID(a)
	runtime, err := OpenFencedStore(base.db, signer, base.clock, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !signer.CanSign() {
		t.Fatal("active signer rejected")
	}
	second, err := runtime.Publish(ctx, configTestNode, "owner", "after-rotation", configAt(1))
	if err != nil {
		t.Fatal(err)
	}
	if second.Signed.KeyID != v2.ConfigSigningKeyID(bp) {
		t.Fatal("wrong signing key")
	}
	batch, err := runtime.Sync(ctx, configTestNode, 1)
	if err != nil {
		t.Fatal(err)
	}
	policyPtr, err := runtime.TrustPolicy(ctx, configTestNode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = v2.VerifyConfigSyncTrust(batch, configTestNode, 1, base.clock(), *policyPtr); err != nil {
		t.Fatal("original cross-key evidence", err)
	}
	runtime.CloseFence()
	oldSigner, _ := NewSigner(base.signer.key)
	reopened, err := OpenFencedStore(base.db, oldSigner, base.clock, opts)
	if err != nil {
		t.Fatal(err)
	}
	if oldSigner.CanSign() {
		t.Fatal("revoked signer regained authority")
	}
	if _, err = reopened.Publish(ctx, configTestNode, "owner", "revoked-publish", configAt(2)); err == nil {
		t.Fatal("revoked publication")
	}
	reopened.CloseFence()
	// Editing/restoring trust history in SQL cannot pass the independent fence.
	raw, _ := json.Marshal(policy)
	if err = base.db.Model(&models.OperationAudit{}).Where("action = ?", "config.trust").Update("details", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	if reopened, err = OpenFencedStore(base.db, signer, base.clock, opts); err == nil {
		reopened.CloseFence()
		t.Fatal("trust snapshot rollback adopted")
	}
}

func TestTrustLostOldPrivateAndInitialDomainBinding(t *testing.T) {
	s, base, opts, _ := fenceFixture(t)
	a := base.signer.key.Public().(ed25519.PublicKey)
	s.CloseFence()
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{94}, 32))
	signer, _ := NewSigner(b)
	signer.rootID = v2.ConfigSigningKeyID(a)
	admin, err := OpenTrustAdministrator(base.db, signer, base.clock, opts, a)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.CloseFence()
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{95}, 32)).Public().(ed25519.PublicKey)
	admin.SetKeyInventory(func() ([]ed25519.PublicKey, error) { return []ed25519.PublicKey{other}, nil })
	plan, err := admin.PlanTrust(context.Background(), b.Public().(ed25519.PublicKey), 0, "revoked", "old key lost")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = admin.UpdateTrust(context.Background(), plan, 0); err != nil {
		t.Fatal(err)
	}
	// Never initialize a fresh store under an unrelated domain label.
	empty, db, _, _ := storeFixture(t)
	fullFenceDB(t, db)
	empty.signer.rootID = signer.rootID + "0"
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	if opened, err := InitializeFencedStore(db, empty.signer, empty.clock, FenceOptions{Directory: dir, InstanceID: "different-instance"}); err == nil {
		opened.CloseFence()
		t.Fatal("arbitrary fresh domain")
	}
	export := filepath.Join(t.TempDir(), "policy.json")
	os.Chmod(filepath.Dir(export), 0700)
	policy, _ := admin.TrustPolicy(context.Background(), configTestNode)
	if err = ExportTrustFile(export, *policy); err != nil {
		t.Fatal(err)
	}
	if err = ExportTrustFile(export, *policy); err == nil {
		t.Fatal("export overwrote existing artifact")
	}
}
