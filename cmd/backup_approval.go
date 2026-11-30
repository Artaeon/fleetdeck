package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/backup"
	"github.com/spf13/cobra"
)

func addRestoreOptions(cmd *cobra.Command) {
	cmd.Flags().Bool("no-start", false, "Skip final application startup after restore")
	cmd.Flags().Bool("files-only", false, "Restore configuration files")
	cmd.Flags().Bool("volumes-only", false, "Restore volumes")
	cmd.Flags().Bool("db-only", false, "Restore databases")
}
func restoreOptions(cmd *cobra.Command) backup.RestoreOptions {
	files, _ := cmd.Flags().GetBool("files-only")
	volumes, _ := cmd.Flags().GetBool("volumes-only")
	database, _ := cmd.Flags().GetBool("db-only")
	noStart, _ := cmd.Flags().GetBool("no-start")
	return backup.RestoreOptions{FilesOnly: files, VolumesOnly: volumes, DBOnly: database, NoStart: noStart}
}
func init() {
	prepare := &cobra.Command{Use: "prepare-restore <project> <backup-id>", Short: "Write the exact restore request for two security-key signatures", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}
		b, err := d.ResolveBackupRecord(p.ID, args[1])
		if err != nil {
			return err
		}
		document, err := backup.PrepareRestore(cfg, d, p, b, restoreOptions(cmd))
		if err != nil {
			return err
		}
		_, err = cmd.OutOrStdout().Write(document)
		return err
	}}
	addRestoreOptions(prepare)
	approve := &cobra.Command{Use: "approve-restore <request-id> <signature-file>", Short: "Verify and register one owner's OpenSSH security-key signature", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		file, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer file.Close()
		sig, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
		if err != nil {
			return err
		}
		owner, err := backup.ApproveRestore(cfg, openDB(), args[0], sig)
		if err != nil {
			return err
		}
		audit.Log("backup.restore.approve", args[0], "signer="+owner, true)
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "Approval recorded for", owner)
		return err
	}}
	status := &cobra.Command{Use: "restore-status <request-id>", Short: "Show the signed request, recorded approvals and consumption state as JSON", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		report, err := openDB().RestoreApprovalStatus(args[0])
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(report)
	}}
	backupCmd.AddCommand(prepare, approve, status)
}
