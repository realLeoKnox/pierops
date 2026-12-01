package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"time"

	"github.com/komari-monitor/komari-agent/internal/configkey"
	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	"github.com/komari-monitor/komari-agent/internal/provisioning"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"github.com/spf13/cobra"
)

func init() {
	var manifest, identity, serverCA, confirm, policyFile, pin, reason string
	var expected uint64
	command := &cobra.Command{Use: "config-trust", Short: "Install an independently authorized offline configuration trust update", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		rejected := errors.New("offline configuration trust update rejected; retain identity, accepted state and fence")
		if runtime.GOOS != "linux" || !filepath.IsAbs(policyFile) || pin == "" || reason == "" {
			return rejected
		}
		prohibited, node, err := mtlstransport.ConfigurationPurposeKeys(identity, serverCA)
		if err != nil || node != confirm {
			return rejected
		}
		dir, name := filepath.Split(policyFile)
		raw, err := configkey.TrustDocument(dir, name)
		if err != nil {
			return rejected
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != pin {
			return rejected
		}
		policy, err := v2.DecodeConfigTrust(bytes.NewReader(raw))
		if err != nil || policy.Reason != reason || policy.ScopeNode != node {
			return rejected
		}
		m, err := provisioning.LoadRuntimeManifest(manifest)
		if err != nil || m.FenceDirectory == "" {
			return rejected
		}
		receiver, err := m.OpenForAdministration(node)
		if err != nil {
			return rejected
		}
		defer receiver.Close()
		if receiver.UpdateTrust(policy, expected, prohibited, time.Now().UTC()) != nil {
			return rejected
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"status": "complete", "trust_generation": policy.Generation, "policy_sha256": v2.ConfigTrustDigest(policy)})
	}}
	command.Flags().StringVar(&manifest, "manifest", "", "Protected runtime manifest")
	command.Flags().StringVar(&identity, "identity-dir", "", "Existing enrolled identity directory")
	command.Flags().StringVar(&serverCA, "server-ca-cert", "", "Separate HTTPS ServerAuth CA file")
	command.Flags().StringVar(&confirm, "confirm-node", "", "Confirm immutable existing node UUID")
	command.Flags().StringVar(&policyFile, "policy", "", "Protected independently authenticated node-scoped trust policy")
	command.Flags().StringVar(&pin, "policy-sha256", "", "Out-of-band full policy SHA-256")
	command.Flags().StringVar(&reason, "reason", "", "Confirm policy change reason")
	command.Flags().Uint64Var(&expected, "expected-generation", 0, "Expected current trust generation")
	RootCmd.AddCommand(command)
}
