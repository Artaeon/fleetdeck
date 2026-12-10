package cmd

import (
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/backup"
	"github.com/fleetdeck/fleetdeck/internal/health"
	"github.com/fleetdeck/fleetdeck/internal/project"
	"github.com/fleetdeck/fleetdeck/internal/ui"
	"github.com/spf13/cobra"
)

func autoSnapshot(projectName, trigger string) error {
	if cfg == nil || !cfg.Backup.AutoSnapshot {
		return nil
	}
	d := openDB()
	p, err := d.GetProject(projectName)
	if err != nil {
		return err
	}
	ui.Info("Creating auto-snapshot before %s...", trigger)
	_, err = backup.CreateBackup(cfg, d, p, "snapshot", "pre-"+trigger, backup.Options{})
	if err != nil {
		audit.Log("backup.create", p.Name, "safety snapshot failed", false)
		return fmt.Errorf("safety snapshot failed: %w", err)
	}
	ui.Success("Auto-snapshot verified")
	if err := backup.EnforceRetention(cfg, d, p.ID); err != nil {
		ui.Warn("Older snapshots retained: %v", err)
	}
	return nil
}

var startCmd = &cobra.Command{
	Use:   "start <name>",
	Short: "Start a stopped project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}

		// Auto-snapshot before start (protects against bad deployments)
		if err := autoSnapshot(p.Name, "start"); err != nil {
			ui.Warn("%v", err)
		}

		ui.Info("Starting %s...", p.Name)
		if err := project.ComposeUp(p.ProjectPath); err != nil {
			d.UpdateProjectStatus(p.Name, "error")
			audit.Log("project.start", p.Name, err.Error(), false)
			return err
		}

		// Wait for the operator-selected readiness deadline.
		ui.Info("Waiting for services to become healthy...")
		timeout, _ := cmd.Flags().GetDuration("timeout")
		report := health.WaitForHealthy(p.ProjectPath, timeout)
		printHealthReport(report)
		if report == nil || !report.Healthy {
			_ = d.UpdateProjectStatus(p.Name, "error")
			return fmt.Errorf("project %s did not become healthy before the readiness deadline", p.Name)
		}

		if err := d.UpdateProjectStatus(p.Name, "running"); err != nil {
			ui.Warn("Could not update status: %v", err)
		}

		audit.Log("project.start", p.Name, "started", true)
		ui.Success("Project %s started", p.Name)
		return nil
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop <name>",
	Short: "Stop a running project (keeps data)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}

		if err := autoSnapshot(p.Name, "stop"); err != nil {
			ui.Warn("%v", err)
		}

		ui.Info("Stopping %s...", p.Name)
		if err := project.ComposeDown(p.ProjectPath); err != nil {
			d.UpdateProjectStatus(p.Name, "error")
			audit.Log("project.stop", p.Name, err.Error(), false)
			return err
		}

		if err := d.UpdateProjectStatus(p.Name, "stopped"); err != nil {
			ui.Warn("Could not update status: %v", err)
		}

		audit.Log("project.stop", p.Name, "stopped", true)
		ui.Success("Project %s stopped", p.Name)
		return nil
	},
}

var restartCmd = &cobra.Command{
	Use:   "restart <name>",
	Short: "Restart all services for a project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		d := openDB()
		p, err := d.GetProject(args[0])
		if err != nil {
			return err
		}

		if err := autoSnapshot(p.Name, "restart"); err != nil {
			ui.Warn("%v", err)
		}

		ui.Info("Restarting %s...", p.Name)
		if err := project.ComposeRestart(p.ProjectPath); err != nil {
			d.UpdateProjectStatus(p.Name, "error")
			audit.Log("project.restart", p.Name, err.Error(), false)
			return err
		}

		// Wait for the operator-selected readiness deadline.
		ui.Info("Waiting for services to become healthy...")
		timeout, _ := cmd.Flags().GetDuration("timeout")
		report := health.WaitForHealthy(p.ProjectPath, timeout)
		printHealthReport(report)
		if report == nil || !report.Healthy {
			_ = d.UpdateProjectStatus(p.Name, "error")
			return fmt.Errorf("project %s did not become healthy before the readiness deadline", p.Name)
		}

		if err := d.UpdateProjectStatus(p.Name, "running"); err != nil {
			ui.Warn("Could not update status: %v", err)
		}

		audit.Log("project.restart", p.Name, "restarted", true)
		ui.Success("Project %s restarted", p.Name)
		return nil
	},
}

func printHealthReport(report *health.HealthReport) {
	if report == nil {
		ui.Warn("Could not determine health status")
		return
	}
	for _, svc := range report.Services {
		switch svc.Health {
		case "healthy", "completed":
			ui.Success("  %s: %s", svc.Name, svc.Health)
		case "restarting":
			ui.Warn("  %s: %s (crash loop detected)", svc.Name, svc.Health)
		case "unhealthy":
			ui.Error("  %s: %s", svc.Name, svc.Health)
		default:
			ui.Warn("  %s: %s", svc.Name, svc.Health)
		}
	}
	if !report.Healthy {
		ui.Warn("Some services are not healthy yet — they may still be starting")
	}
}

func init() {
	startCmd.Flags().Duration("timeout", 30*time.Second, "Maximum wait for readiness")
	restartCmd.Flags().Duration("timeout", 30*time.Second, "Maximum wait for readiness")
	rootCmd.AddCommand(startCmd)
	rootCmd.AddCommand(stopCmd)
	rootCmd.AddCommand(restartCmd)
}
