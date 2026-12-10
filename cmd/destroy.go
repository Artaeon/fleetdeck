package cmd

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/backup"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/project"
	"github.com/fleetdeck/fleetdeck/internal/ui"
	"github.com/spf13/cobra"
)

var destroyCmd = &cobra.Command{
	Use:   "destroy <name>",
	Short: "Stop a project and remove only an empty registration",
	Long:  "Stop the project and unregister it only if there are no recovery records, credentials or history. Keep repositories, files, volumes and OS accounts for separately reviewed cleanup. Review remaining SSH access on the host.",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		for _, flag := range []string{"keep-data", "keep-repo"} {
			keep, err := cmd.Flags().GetBool(flag)
			if err != nil || !keep {
				return fmt.Errorf("destroy preserves repositories and files, review permanent removal separately")
			}
		}
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}
		force, _ := cmd.Flags().GetBool("force")
		if !force {
			fmt.Fprintf(cmd.OutOrStdout(), "Stop %s and remove its registration if empty? Files, accounts and repository stay in place. [y/N] ", p.Name)
			answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			switch strings.ToLower(strings.TrimSpace(answer)) {
			case "y", "yes":
			default:
				return nil
			}
		}
		// Do not run automatic retention during decommission. An earlier copy can
		// be the only useful one if the project is already unhealthy.
		if cfg.Backup.AutoSnapshot {
			if _, err = backup.CreateBackup(cfg, d, p, "snapshot", "pre-destroy", backup.Options{}); err != nil {
				audit.Log("backup.create", p.Name, "retirement snapshot failed", false)
				return fmt.Errorf("retirement stopped before shutdown: %w", err)
			}
		}
		err = retireProject(d, p, project.ComposeDown)
		audit.Log("project.retire", p.Name, "repository, accounts and files preserved", err == nil)
		if err != nil {
			return err
		}
		ui.Success("Stopped and unregistered. Review remaining files, volumes, accounts, SSH access and repository separately.")
		return nil
	},
}

func retireProject(d *db.DB, p *db.Project, stop func(string) error) error {
	current, err := d.GetProject(p.Name)
	if err != nil || current.ID != p.ID || current.ProjectPath != p.ProjectPath {
		return fmt.Errorf("project changed before retirement")
	}
	if err = stop(p.ProjectPath); err != nil {
		return fmt.Errorf("shutdown failed, registration retained: %w", err)
	}
	if err = d.MarkStoppedForRetirement(p); err != nil {
		return fmt.Errorf("shutdown completed, verify project state: %w", err)
	}
	if err = d.UnregisterStopped(p.Name, p.ID); err != nil {
		return fmt.Errorf("stopped with files, accounts and repository preserved, review remaining access and catalog: %w", err)
	}
	return nil
}

func init() {
	destroyCmd.Flags().Bool("keep-data", true, "Preserve project files and OS account (required, retained for compatibility)")
	destroyCmd.Flags().Bool("keep-repo", true, "Preserve repository (required, retained for compatibility)")
	destroyCmd.Flags().BoolP("force", "f", false, "Skip the stop prompt only")
	rootCmd.AddCommand(destroyCmd)
}
