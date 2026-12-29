package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A mistaken fallthrough to Serve must not hang the suite or touch real paths.
func TestCheckAgentUID(t *testing.T) {
	if os.Getenv("PIEROPS_TEST_HELPER_CHILD") == "1" {
		os.Args = append([]string{"helper"}, os.Args[3:]...)
		main()
		return
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	socket := filepath.Join(dir, "helper.sock")
	config := filepath.Join(dir, "policy.json")
	raw, err := json.Marshal(map[string]any{"allowed_uids": []int{1234}, "state_dir": state, "socket_path": socket})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"1234", "0", "-1", "", "4294967295", "not-a-uid"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCheckAgentUID$", "--", "--config", config, "--check-agent-uid="+uid)
		cmd.Env = append(os.Environ(), "PIEROPS_TEST_HELPER_CHILD=1")
		out, err := cmd.CombinedOutput()
		expired := ctx.Err() != nil
		cancel()
		if expired || (err == nil) != (uid == "1234") || (uid == "0" && !strings.Contains(string(out), "denied by allowed_uids")) {
			t.Fatalf("unexpected UID check for %q: %v %s", uid, err, out)
		}
		for _, p := range []string{state, socket} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Fatal("UID inspection touched runtime resources")
			}
		}
	}
}
