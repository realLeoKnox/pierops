//go:build unix

package provisioning

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRuntimeManifestNeverInitializesMissingState(t *testing.T) {
	dir, v, _, now := receiverFixture(t)
	_ = v
	_ = now
	m := RuntimeManifest{Version: 1, KeyDirectory: dir, PublicKeyFile: "missing.pem", ExpectedKeyID: "not-a-key", StateDirectory: filepath.Join(dir, "missing"), PollSeconds: 2}
	raw, _ := json.Marshal(m)
	file := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadRuntimeManifest(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loaded.Open(receiverNode); err == nil {
		t.Fatal("missing state initialized")
	}
	if _, err := os.Stat(m.StateDirectory); !os.IsNotExist(err) {
		t.Fatal("state directory was created")
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Human whitespace is allowed, semantic/field aliases remain rejected.
	if _, err := LoadRuntimeManifest(file); err != nil {
		t.Fatal(err)
	}
}
func TestSyncCancellationBeforeFirstRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { defer close(done); (&Receiver{}).RunSync(ctx, nil, time.Second, nil, nil, nil) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sync task did not cancel")
	}
}
