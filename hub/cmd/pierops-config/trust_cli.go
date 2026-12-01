package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/komari-monitor/komari/internal/configkey"
	"github.com/komari-monitor/komari/internal/pki"
	"github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func runTrust(command string, args []string, out, errout io.Writer) int {
	fail := func() int {
		fmt.Fprintln(errout, "offline trust operation rejected; retain original state and use check/recover for diagnosis")
		return 1
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	manifest := fs.String("manifest", "", "")
	confirm := fs.String("confirm-instance", "", "")
	rootFile := fs.String("root-public-key", "", "")
	policyFile := fs.String("policy", "", "")
	pin := fs.String("policy-sha256", "", "")
	expected := fs.Uint64("expected-generation", 0, "")
	reason := fs.String("reason", "", "")
	newKey := fs.String("new-public-key", "", "")
	keyID := fs.String("key-id", "", "")
	state := fs.String("state", "", "")
	oldState := fs.String("old-state", "overlap", "")
	output := fs.String("out", "", "")
	node := fs.String("node", "", "")
	pkiDir := fs.String("pki-dir", os.Getenv("PIEROPS_PKI_DIR"), "")
	serverCert := fs.String("server-cert", os.Getenv("PIEROPS_MTLS_SERVER_CERT"), "")
	serverCA := fs.String("server-ca", os.Getenv("PIEROPS_MTLS_SERVER_CA"), "")
	ticketFile := fs.String("ticket-key-file", os.Getenv("PIEROPS_TICKET_KEY_FILE"), "")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return fail()
	}
	d, e := provisioning.LoadDeployment(*manifest)
	if e != nil || *confirm != d.InstanceID {
		return fail()
	}
	signer, e := d.LoadSigner()
	if e != nil {
		return fail()
	}
	db, e := d.OpenDatabase(false)
	if e != nil {
		return fail()
	}
	sql, e := db.DB()
	if e != nil {
		return fail()
	}
	defer sql.Close()
	readPub := func(path string) (ed25519.PublicKey, error) {
		if !filepath.IsAbs(path) {
			return nil, provisioning.ErrKeyPurpose
		}
		dir, name := filepath.Split(path)
		return configkey.Public(dir, name)
	}
	var root ed25519.PublicKey
	if *rootFile != "" {
		root, e = readPub(*rootFile)
		if e != nil {
			return fail()
		}
	}
	root, e = provisioning.AdministratorRoot(db, signer, root)
	if e != nil {
		return fail()
	}
	store, e := provisioning.OpenTrustAdministrator(db, signer, nil, d.FenceOptions(), root)
	if e != nil {
		return fail()
	}
	defer store.CloseFence()
	// New trust authorization requires the actual PKI/ServerAuth/ticket material,
	// not only inventory_complete in a caller-supplied manifest.
	cfg, e := pki.ResolvePKIDirConfig(*pkiDir, pki.DefaultTrustDomain)
	if e != nil {
		return fail()
	}
	authority, e := pki.LoadIssuingAuthority(cfg, time.Now().UTC())
	if e != nil {
		return fail()
	}
	if !filepath.IsAbs(*ticketFile) {
		return fail()
	}
	ticketDir, ticketName := filepath.Split(*ticketFile)
	ticket, e := configkey.Private(ticketDir, ticketName)
	if e != nil {
		return fail()
	}
	defer clear(ticket)
	inventory := func() ([]ed25519.PublicKey, error) {
		refs := append(append([]provisioning.PublicKeyFile{d.TicketKey}, d.CAKeys...), d.ReleaseKeys...)
		return provisioning.LiveInventory(authority, ticket.Public().(ed25519.PublicKey), *serverCert, *serverCA, refs)
	}
	if e = store.SetKeyInventory(inventory); e != nil {
		return fail()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	result := 1
	e = authority.WithProvisioningInventory(func() error {
		result = func() int {
			var policy v2.ConfigTrustPolicy
			switch command {
			case "trust-plan":
				if *keyID != "" {
					if *newKey != "" {
						return fail()
					}
					policy, e = store.PlanTrustState(ctx, *keyID, *state, *expected, *reason)
					if e != nil {
						return fail()
					}
					break
				}
				pub, e := readPub(*newKey)
				if e != nil {
					return fail()
				}
				policy, e = store.PlanTrust(ctx, pub, *expected, *oldState, *reason)
				if e != nil {
					return fail()
				}
			case "trust-update":
				if !filepath.IsAbs(*policyFile) || *pin == "" || *reason == "" {
					return fail()
				}
				dir, name := filepath.Split(*policyFile)
				raw, e := configkey.TrustDocument(dir, name)
				if e != nil {
					return fail()
				}
				sum := sha256.Sum256(raw)
				if hex.EncodeToString(sum[:]) != *pin {
					return fail()
				}
				policy, e = v2.DecodeConfigTrust(bytes.NewReader(raw))
				if e != nil || policy.Reason != *reason || len(policy.History) != 0 {
					return fail()
				}
				policy, e = store.UpdateTrust(ctx, policy, *expected)
				if e != nil {
					return fail()
				}
			case "trust-export":
				p, e := store.TrustPolicy(ctx, *node)
				if e != nil || p == nil {
					return fail()
				}
				policy = *p
			default:
				return fail()
			}
			if *output != "" {
				if e = provisioning.ExportTrustFile(*output, policy); e != nil {
					return fail()
				}
			} else if command != "trust-update" {
				return fail()
			}
			if json.NewEncoder(out).Encode(map[string]any{"command": command, "trust_generation": policy.Generation, "policy_sha256": v2.ConfigTrustDigest(policy), "status": "complete"}) != nil {
				return 1
			}
			return 0
		}()
		return nil
	})
	if e != nil {
		return fail()
	}
	return result

}
