package cmd

import (
	"github.com/fleetdeck/fleetdeck/internal/backup"
	"github.com/fleetdeck/fleetdeck/internal/ui"
	"github.com/spf13/cobra"
)

func init() {
	var expected string
	c := &cobra.Command{Use: "register <project> <backup-uuid>", Short: "Verify and register a transferred backup in the configured backup store", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := openDB()
			p, err := d.GetProject(args[0])
			if err != nil {
				return err
			}
			if err := backup.Register(d, cfg.Backup.BasePath, p, args[1], expected); err != nil {
				return err
			}
			ui.Success("Verified and registered backup %s for %s", args[1], p.Name)
			return nil
		}}
	c.Flags().StringVar(&expected, "manifest-sha256", "", "Expected SHA-256 of manifest.json from the trusted backup inventory")
	_ = c.MarkFlagRequired("manifest-sha256")
	backupCmd.AddCommand(c)
}
