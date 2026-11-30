package cmd

import (
	"errors"
	"runtime"

	"github.com/komari-monitor/komari-agent/internal/enrollment"
	"github.com/komari-monitor/komari-agent/internal/provisioning"
	"github.com/spf13/cobra"
)

func init() {
	var manifest, identity, confirm string
	command := &cobra.Command{Use: "config-init", Short: "Explicitly initialize empty provisioning candidate state", RunE: func(cmd *cobra.Command, args []string) error {
		if runtime.GOOS != "linux" {
			return errors.New("provisioning runtime requires Linux")
		}
		metadata, _, _, err := enrollment.LoadIdentity(identity)
		if err != nil {
			return err
		}
		if confirm != metadata.NodeUUID {
			return errors.New("explicit node confirmation required")
		}
		m, err := provisioning.LoadRuntimeManifest(manifest)
		if err != nil {
			return err
		}
		receiver, err := m.Initialize(metadata.NodeUUID)
		if err != nil {
			return err
		}
		receiver.Close()
		return nil
	}}
	command.Flags().StringVar(&manifest, "manifest", "", "Protected runtime manifest")
	command.Flags().StringVar(&identity, "identity-dir", "", "Existing enrolled identity directory")
	command.Flags().StringVar(&confirm, "confirm-node", "", "Confirm existing immutable node UUID")
	RootCmd.AddCommand(command)
}
