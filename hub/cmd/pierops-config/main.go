// Command pierops-config is an offline configuration fence administration tool.
// It never generates keys, serves HTTP or starts an Agent/Hub runtime.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/provisioning"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
func run(args []string, out, errout io.Writer) int {
	usage := func() {
		fmt.Fprintln(errout, "Usage: pierops-config <init|check|recover|trust-plan|trust-update|trust-export> --manifest /absolute/deployment.json [--confirm-instance ID]")
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		usage()
		return 0
	}
	if len(args) == 0 {
		usage()
		return 2
	}
	command := args[0]
	if command == "trust-plan" || command == "trust-update" || command == "trust-export" {
		return runTrust(command, args[1:], out, errout)
	}
	if command != "init" && command != "check" && command != "recover" {
		usage()
		return 2
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	manifest := fs.String("manifest", "", "protected manifest path")
	confirm := fs.String("confirm-instance", "", "instance confirmation")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *manifest == "" {
		usage()
		return 2
	}
	deployment, err := provisioning.LoadDeployment(*manifest)
	fail := func() int {
		fmt.Fprintln(errout, "configuration tool rejected input or state; no trust reset performed")
		return 1
	}
	if err != nil {
		return fail()
	}
	if command != "check" && *confirm != deployment.InstanceID {
		fmt.Fprintln(errout, "write operation requires matching --confirm-instance")
		return 2
	}
	signer, err := deployment.LoadSigner()
	if err != nil {
		return fail()
	}
	db, err := deployment.OpenDatabase(command == "check")
	if err != nil {
		return fail()
	}
	sql, err := db.DB()
	if err != nil {
		return fail()
	}
	defer sql.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	if command == "init" {
		if !db.Migrator().HasTable(&models.Client{}) {
			return fail()
		}
		base, err := provisioning.NewStore(db, signer, nil)
		if err != nil {
			return fail()
		}
		if err = base.Migrate(ctx); err != nil {
			return fail()
		}
		store, err := provisioning.InitializeFencedStore(db, signer, nil, deployment.FenceOptions())
		if err != nil {
			return fail()
		}
		store.CloseFence()
	} else if command == "recover" {
		store, err := provisioning.OpenFencedStore(db, signer, nil, deployment.FenceOptions())
		if err != nil {
			return fail()
		}
		store.CloseFence()
	}
	diagnosis, err := provisioning.InspectFence(ctx, db, signer, deployment.FenceOptions())
	report := struct {
		Command  string `json:"command"`
		ReadOnly bool   `json:"read_only"`
		provisioning.FenceDiagnosis
	}{command, command == "check", diagnosis}
	if json.NewEncoder(out).Encode(report) != nil {
		return 1
	}
	if err != nil || diagnosis.State != "ready" {
		return 3
	}
	return 0
}
