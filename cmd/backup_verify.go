package cmd

import (
	"fmt"

	"github.com/fleetdeck/fleetdeck/internal/backup"
	"github.com/fleetdeck/fleetdeck/internal/ui"
	"github.com/spf13/cobra"
)

var backupVerifyCmd = &cobra.Command{
	Use:   "verify <project-name> <backup-id>",
	Short: "Verify the integrity of a backup",
	Long: `Verifies that all component files in a backup exist and pass integrity checks.

New backups record SHA-256 for every component. Database dumps and volume archives
are also checked as gzip streams. Version 1 archives without a recorded digest
receive a gzip integrity check.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}

		backupID := args[1]

		record, err := d.ResolveBackupRecord(p.ID, backupID)
		if err != nil {
			return err
		}

		ui.Info("Verifying backup %s for %s...", record.ID, ui.Bold(p.Name))
		fmt.Println()

		results, err := backup.VerifyExpectedBackup(record.Path, record.ManifestSHA256)
		if err != nil {
			return fmt.Errorf("verification failed: %w", err)
		}

		// Print results
		for _, r := range results {
			switch r.Status {
			case backup.VerifyOK:
				if r.Component.Checksum == "" {
					ui.Warn("%-40s OK (legacy gzip integrity only)", r.Component.Name)
				} else {
					ui.Success("%-40s %s", r.Component.Name, "OK (SHA-256)")
				}
			case backup.VerifyMissing:
				ui.Error("%-40s %s", r.Component.Name, "MISSING")
			case backup.VerifyFailed:
				ui.Error("%-40s %s (%v)", r.Component.Name, "FAILED", r.Error)
			}
		}

		total, ok, failed, missing := backup.CountResults(results)
		fmt.Println()
		ui.Info("Total: %d  OK: %d  Failed: %d  Missing: %d", total, ok, failed, missing)

		if backup.HasFailures(results) {
			fmt.Println()
			return fmt.Errorf("backup verification failed")
		}

		fmt.Println()
		ui.Success("Backup verification passed")
		return nil
	},
}

func init() {
	backupCmd.AddCommand(backupVerifyCmd)
}
