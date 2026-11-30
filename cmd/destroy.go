package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/project"
	"github.com/fleetdeck/fleetdeck/internal/ui"
	"github.com/spf13/cobra"
)

var destroyCmd = &cobra.Command{
	Use:   "destroy <name>",
	Short: "Destroy a project (removes user, containers, optionally data)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		keepData, _ := cmd.Flags().GetBool("keep-data")
		keepRepo, _ := cmd.Flags().GetBool("keep-repo")
		force, _ := cmd.Flags().GetBool("force")

		d := openDB()
		p, err := d.GetProject(name)
		if err != nil {
			return err
		}

		if !force {
			fmt.Printf("Are you sure you want to destroy project %s? [y/N] ", ui.Bold(name))
			reader := bufio.NewReader(os.Stdin)
			answer, _ := reader.ReadString('\n')
			answer = strings.TrimSpace(strings.ToLower(answer))
			if answer != "y" && answer != "yes" {
				ui.Info("Aborted")
				return nil
			}
		}

		// Auto-snapshot before destruction
		autoSnapshot(name, "destroy")

		totalSteps := 4

		// Step 1: Stop containers
		ui.Step(1, totalSteps, "Stopping containers...")
		release, err := project.PrepareRemoval(d, p)
		if err != nil {
			return err
		}
		defer release()
		ui.Success("Containers stopped")

		// Step 2: Delete GitHub repo if needed
		if p.GitHubRepo != "" && p.Source == "created" && !keepRepo {
			ui.Step(2, totalSteps, "Deleting GitHub repository...")
			if err := project.DeleteGitHubRepo(p.GitHubRepo); err != nil {
				return fmt.Errorf("deleting GitHub repository: %w", err)
			} else {
				p.GitHubRepo = ""
				if err := d.UpdateProject(p); err != nil {
					return fmt.Errorf("recording repository deletion: %w", err)
				}
				ui.Success("GitHub repository deleted")
			}
		} else {
			ui.Step(2, totalSteps, "Keeping GitHub repository")
		}

		// Step 3: Remove data/user
		if !keepData && project.OwnsDirectory(p) {
			ui.Step(3, totalSteps, "Removing project data and user...")
			if err := os.RemoveAll(p.ProjectPath); err != nil {
				return fmt.Errorf("removing directory: %w", err)
			}
			if p.Source == "created" && p.LinuxUser == project.LinuxUserName(name) {
				if err := project.DeleteLinuxUser(name); err != nil {
					return fmt.Errorf("removing project user: %w", err)
				}
			}
			ui.Success("Project data removed")
		} else {
			ui.Step(3, totalSteps, "Keeping project data")
		}

		// Step 4: Remove from database
		ui.Step(4, totalSteps, "Removing from database...")
		if err := d.DeleteProjectIfID(name, p.ID); err != nil {
			return fmt.Errorf("removing registry entry: %w", err)
		}
		audit.Log("project.destroy", name, "destroyed cleanly", true)
		ui.Success("Project %s destroyed", ui.Bold(name))
		return nil
	},
}

func init() {
	destroyCmd.Flags().Bool("keep-data", false, "Keep project data on disk")
	destroyCmd.Flags().Bool("keep-repo", false, "Keep GitHub repository")
	destroyCmd.Flags().BoolP("force", "f", false, "Skip confirmation prompt")

	rootCmd.AddCommand(destroyCmd)
}
