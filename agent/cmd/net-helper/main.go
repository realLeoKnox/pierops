// Command net-helper runs the isolated PierOps Fabric privileged helper
// (`pierops-net-helper`). It listens on a restricted Unix domain socket,
// verifies peer credentials and Hub Ed25519 tickets independently, generates
// WireGuard keys locally (0600), and enforces local rollback on startup/timeout.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/komari-monitor/komari-agent/internal/nethelper"
)

func main() {
	configPath := flag.String("config", "/etc/pierops/net-helper.json", "Path to pierops-net-helper JSON policy file")
	var checkUID *int
	flag.Func("check-agent-uid", "Check the Agent service UID against allowed_uids and exit without starting the helper", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil || n == 1<<32-1 || int(n) < 0 || checkUID != nil {
			return fmt.Errorf("expected one decimal Agent UID")
		}
		uid := int(n)
		checkUID = &uid
		return nil
	})
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected positional argument")
	}

	raw, err := os.ReadFile(*configPath)
	if err != nil {
		log.Fatalf("failed to read net-helper config %s: %v", *configPath, err)
	}
	var policy nethelper.Policy
	if err := json.Unmarshal(raw, &policy); err != nil {
		log.Fatalf("failed to parse net-helper config: %v", err)
	}

	// Do not initialize state, replay storage, recovery or the network backend.
	if checkUID != nil {
		if len(policy.AllowedUIDs) == 0 && *checkUID != 0 {
			log.Fatal("no explicit allowed_uids: non-root access depends on the running helper UID")
		}
		if !policy.AllowsPeerUID(*checkUID) {
			log.Fatal("Agent service UID denied by allowed_uids; check the Agent service account, not execution_user")
		}
		fmt.Println("Agent UID allowed by policy; socket permissions and tickets not checked")
		return
	}

	mgr, err := nethelper.NewManager(policy, nethelper.NewPlatformBackend())
	if err != nil {
		log.Fatalf("invalid net-helper policy: %v", err)
	}
	srv, err := nethelper.NewServer(policy, mgr)
	if err != nil {
		log.Fatalf("failed to initialize net-helper server: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if rolled, recErr := mgr.RecoverExpired(ctx); recErr != nil {
		log.Printf("startup recovery encountered error (rolled=%d): %v", rolled, recErr)
	} else if rolled > 0 {
		log.Printf("startup recovery automatically rolled back %d expired pending transaction(s)", rolled)
	}
	if restored, resErr := mgr.RestoreCommitted(ctx); resErr != nil {
		log.Printf("startup committed restore encountered error (restored=%d): %v", restored, resErr)
	} else if restored > 0 {
		log.Printf("startup restored %d committed Fabric interface(s)", restored)
	}

	log.Printf("pierops-net-helper listening on %s (state_dir=%s)", policy.SocketPath, policy.StateDir)
	if err := srv.Serve(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "pierops-net-helper exited with error: %v\n", err)
		os.Exit(1)
	}
}
