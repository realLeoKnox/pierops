//go:build unix

package provisioning

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func TestOfflineReviewReadonlyAndForwardOnly(t *testing.T) {
	for _, point := range []string{"before_rename", "after_rename"} {
		t.Run(point, func(t *testing.T) {
			dir, v, key, now := receiverFixture(t)
			fence := t.TempDir()
			os.Chmod(fence, 0700)
			r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
			if e != nil {
				t.Fatal(e)
			}
			raw := receiverConfig(t, key, 0, now)
			if _, e = r.Accept(bytes.NewReader(raw), nil, nil, now); e != nil {
				t.Fatal(e)
			}
			r.disk.hook = func(at string) error {
				if at == point {
					return errors.New("power loss")
				}
				return nil
			}
			if e = r.Activate(nil, nil, now); e == nil {
				t.Fatal("fault not reached")
			}
			r.Close()
			keyDir := t.TempDir()
			os.Chmod(keyDir, 0700)
			der, _ := x509.MarshalPKIXPublicKey(v.pinned)
			os.WriteFile(filepath.Join(keyDir, "root.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0600)
			m := RuntimeManifest{KeyDirectory: keyDir, PublicKeyFile: "root.pem", ExpectedKeyID: v2.ConfigSigningKeyID(v.pinned), StateDirectory: dir, FenceDirectory: fence}
			before, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
			out, e := InspectRuntime(m, receiverNode, now, false, "")
			if e != nil {
				t.Fatal(e)
			}
			if opened, e := OpenProtectedReceiverForAdministration(dir, fence, receiverNode, v, now); e == nil {
				opened.Close()
				t.Fatal("administration implicitly repaired pending state")
			}
			after, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
			if !bytes.Equal(before, after) {
				t.Fatal("read-only check mutated fence")
			}
			if point == "before_rename" {
				if out.Status != "pending_old_review_required" {
					t.Fatal(out)
				}
				if _, e = InspectRuntime(m, receiverNode, now, true, "reviewed original state"); e == nil {
					t.Fatal("pending-old forced reset")
				}
				return
			}
			if out.Status != "pending_forward" {
				t.Fatal(out)
			}
			if _, e = InspectRuntime(m, receiverNode, now, true, ""); e == nil {
				t.Fatal("missing review reason")
			}
			if _, e = InspectRuntime(m, receiverNode, now, true, "verified forward target"); e != nil {
				t.Fatal(e)
			}
			reopened, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, false)
			if e != nil {
				t.Fatal(e)
			}
			defer reopened.Close()
			if len(reopened.fence.state.Reviews) != 1 || reopened.fence.state.Reviews[0].Action != "finalize_forward" {
				t.Fatal("missing durable review")
			}
		})
	}
}
func TestDiscardProgressRequiresExactReviewPreservesAuthority(t *testing.T) {
	dir, v, key, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	raw := receiverConfig(t, key, 0, now)
	r.Accept(bytes.NewReader(raw), nil, nil, now)
	r.Activate(nil, nil, now)
	r.RecoveryRequest(now)
	progress, _ := r.disk.read("recovery.json")
	accepted, _ := r.disk.read("accepted.json")
	active, _ := r.disk.read("active.json")
	if e = r.DiscardRecovery("bad", "offline review", now); e == nil {
		t.Fatal("missing exact metadata pin")
	}
	if e = r.DiscardRecovery(rawDigest(progress), "offline review", now); e != nil {
		t.Fatal(e)
	}
	a, _ := r.disk.read("accepted.json")
	b, _ := r.disk.read("active.json")
	if !bytes.Equal(a, accepted) || !bytes.Equal(b, active) {
		t.Fatal("manual progress review changed authority")
	}
	q, e := r.RecoveryRequest(now)
	if e != nil || q.BaseRevision != 1 || q.TargetRevision != 0 {
		t.Fatal(q, e)
	}
	if len(r.fence.state.Reviews) != 1 {
		t.Fatal("review not durable")
	}
}

func TestReadonlyDiagnosisExplainsPersistedRecoveryBudget(t *testing.T) {
	dir, v, _, now := receiverFixture(t)
	fence := t.TempDir()
	os.Chmod(fence, 0700)
	r, e := OpenProtectedReceiver(dir, fence, receiverNode, v, now, true)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < v2.MaxConfigRecoveryAttempts; i++ {
		if _, e = r.RecoveryRequest(now); e != nil {
			t.Fatal(e)
		}
	}
	r.Close()
	keyDir := t.TempDir()
	os.Chmod(keyDir, 0700)
	der, _ := x509.MarshalPKIXPublicKey(v.pinned)
	os.WriteFile(filepath.Join(keyDir, "root.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0600)
	m := RuntimeManifest{KeyDirectory: keyDir, PublicKeyFile: "root.pem", ExpectedKeyID: v2.ConfigSigningKeyID(v.pinned), StateDirectory: dir, FenceDirectory: fence}
	before, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
	diagnosis, e := InspectRuntime(m, receiverNode, now, false, "")
	if e != nil || diagnosis.Progress == nil || diagnosis.Progress.State != "budget_exhausted" || diagnosis.Progress.Attempts != 32 {
		t.Fatal(diagnosis, e)
	}
	after, _ := os.ReadFile(filepath.Join(fence, "fence.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("budget diagnosis reset progress")
	}
}
