package cmd

import (
	"github.com/fleetdeck/fleetdeck/internal/releasejob"
	"github.com/spf13/cobra"
)

func init() {
	var target, project, adapter, key string
	c := &cobra.Command{Use: "rehearse", Short: "Run a recovery rehearsal on the isolated worker and sign its result", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		return releasejob.RunRehearsal(c.Context(), c.InOrStdin(), c.OutOrStdout(), target, project, adapter, key)
	}}
	c.Flags().StringVar(&target, "target", "", "Enrolled production target ID")
	c.Flags().StringVar(&project, "project", "", "Enrolled project name")
	c.Flags().StringVar(&adapter, "adapter", "", "Absolute path to the worker's enrolled application adapter")
	c.Flags().StringVar(&key, "signing-key", "", "Private Ed25519 worker key")
	for _, f := range []string{"target", "project", "adapter", "signing-key"} {
		_ = c.MarkFlagRequired(f)
	}
	releaseCmd.AddCommand(c)
}
