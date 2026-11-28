package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/komari-monitor/komari-agent/internal/enrollment"
	"github.com/spf13/cobra"
)

var (
	enrollEndpoint   string
	enrollStateDir   string
	enrollCACert     string
	enrollTokenStdin bool
)

var enrollCmd = &cobra.Command{
	Use:   "enroll",
	Short: "Enroll this node against PierOps Hub using a one-time grant token (stdin only)",
	Long: `Generate a local Ed25519 TLS keypair and CSR, authenticate to PierOps Hub
over verified HTTPS using a one-time enrollment token read from stdin, and
persist the issued node identity and certificate chain locally.

Raw enrollment tokens are intentionally NOT accepted as command-line flags to
avoid leaking credentials in process lists or shell history.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(enrollEndpoint) == "" || strings.TrimSpace(enrollStateDir) == "" {
			return errors.New("--endpoint and --state-dir are required")
		}
		if !enrollTokenStdin {
			fmt.Fprint(os.Stderr, "Enter one-time enrollment token: ")
		}
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return fmt.Errorf("failed to read enrollment token from stdin: %w", err)
		}
		token := strings.TrimSpace(line)
		if token == "" {
			return errors.New("empty enrollment token")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		id, err := enrollment.Enroll(ctx, enrollment.Options{
			Endpoint: enrollEndpoint,
			Token:    token,
			StateDir: enrollStateDir,
			CACert:   enrollCACert,
		})
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"status":        "enrolled",
			"node_uuid":     id.NodeUUID,
			"trust_domain":  id.TrustDomain,
			"serial_number": id.SerialNumber,
			"not_after":     id.NotAfter.Format(time.RFC3339),
			"state_dir":     enrollStateDir,
		})
	},
}

func init() {
	enrollCmd.Flags().StringVar(&enrollEndpoint, "endpoint", "", "Verified HTTPS Hub base URL (e.g. https://hub.example)")
	enrollCmd.Flags().StringVar(&enrollStateDir, "state-dir", "/var/lib/pierops-agent/identity", "Local 0700 directory for immutable identity generations and enrollment checkpoints")
	enrollCmd.Flags().StringVar(&enrollCACert, "ca-cert", "", "Optional PEM path for private Hub HTTPS server CA")
	enrollCmd.Flags().BoolVar(&enrollTokenStdin, "token-stdin", false, "Read one-time enrollment token from stdin without prompting")
	RootCmd.AddCommand(enrollCmd)
}
