package cmd

import (
	"encoding/json"

	"github.com/komari-monitor/komari-agent/internal/delivery"
	"github.com/spf13/cobra"
)

func newPlanInstallCommand() *cobra.Command {
	o := delivery.Options{OS: "linux", Arch: "amd64"}
	c := &cobra.Command{
		Use: "plan-install", Short: "Preview the future Linux installation workflow without changing this host",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := delivery.BuildPlan(o)
			if err != nil {
				return err
			}
			e := json.NewEncoder(cmd.OutOrStdout())
			e.SetIndent("", "  ")
			return e.Encode(p)
		},
	}
	c.Flags().StringVar(&o.OS, "os", o.OS, "Requested target OS (planning only)")
	c.Flags().StringVar(&o.Arch, "arch", o.Arch, "Requested target architecture (amd64 or arm64)")
	c.Flags().BoolVar(&o.WithNetHelper, "with-net-helper", false, "Include the optional helper in the plan; does not enable network writes")
	return c
}

func init() { RootCmd.AddCommand(newPlanInstallCommand()) }
