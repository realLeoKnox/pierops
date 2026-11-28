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
	"syscall"

	"github.com/komari-monitor/komari-agent/internal/nethelper"
)

func main() {
	configPath := flag.String("config", "/etc/pierops/net-helper.json", "Path to pierops-net-helper JSON policy file")
	flag.Parse()

	raw, err := os.ReadFile(*configPath)
	if err != nil {
		log.Fatalf("failed to read net-helper config %s: %v", *configPath, err)
	}
	var policy nethelper.Policy
	if err := json.Unmarshal(raw, &policy); err != nil {
		log.Fatalf("failed to parse net-helper config: %v", err)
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
