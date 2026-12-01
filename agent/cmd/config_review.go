package cmd

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/komari-monitor/komari-agent/internal/enrollment"
	"github.com/komari-monitor/komari-agent/internal/provisioning"
	"github.com/spf13/cobra"
)

func init() {
	for _, name := range []string{"config-check", "config-recover", "config-discard-progress"} {
		var manifest, identity, confirm, reason, pin string
		command := &cobra.Command{Use: name, Short: "Offline diagnosis or explicitly reviewed forward-only configuration recovery", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			rejected := errors.New("offline configuration review rejected; retain identity and all trusted watermarks")
			metadata, _, _, e := enrollment.LoadIdentity(identity)
			if e != nil || metadata.NodeUUID != confirm {
				return rejected
			}
			m, e := provisioning.LoadRuntimeManifest(manifest)
			if e != nil {
				return rejected
			}
			if cmd.Name() == "config-discard-progress" {
				r, e := m.OpenForAdministration(metadata.NodeUUID)
				if e != nil {
					return rejected
				}
				defer r.Close()
				if r.DiscardRecovery(pin, reason, time.Now().UTC()) != nil {
					return rejected
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"status": "progress_discarded_with_review"})
			}
			out, e := provisioning.InspectRuntime(m, metadata.NodeUUID, time.Now().UTC(), cmd.Name() == "config-recover", reason)
			if e != nil {
				return rejected
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		}}
		command.Flags().StringVar(&manifest, "manifest", "", "Protected runtime manifest")
		command.Flags().StringVar(&identity, "identity-dir", "", "Existing immutable identity")
		command.Flags().StringVar(&confirm, "confirm-node", "", "Confirm node UUID")
		if name != "config-check" {
			command.Flags().StringVar(&reason, "reason", "", "Explicit offline review reason")
		}
		if name == "config-discard-progress" {
			command.Flags().StringVar(&pin, "progress-sha256", "", "Full independently reviewed recovery.json digest")
		}
		RootCmd.AddCommand(command)
	}
}
