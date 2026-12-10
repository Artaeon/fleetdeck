package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/securitywatch"
	"github.com/spf13/cobra"
	"time"
)

var releaseStatusCheck = &cobra.Command{Use: "release-status", Short: "Read the installed CLI's release status without scanning workloads or sending notifications", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	v, sha, e := installedBuild(ctx)
	if e != nil {
		return e
	}
	c := securitywatch.New()
	c.SourceCommit = sha
	c.SourceBranch, _ = cmd.Flags().GetString("source-branch")
	c.IncludeCandidates, _ = cmd.Flags().GetBool("release-candidates")
	if c.SourceBranch != "" && c.IncludeCandidates {
		return fmt.Errorf("select one release channel")
	}
	repo, _ := cmd.Flags().GetString("repository")
	r := c.CheckRelease(ctx, repo, v)
	if e = json.NewEncoder(cmd.OutOrStdout()).Encode(r); e != nil {
		return e
	}
	if r.Status == "unknown" {
		return fmt.Errorf("release comparison incomplete")
	}
	return nil
}}

func init() {
	releaseStatusCheck.Flags().String("repository", "Artaeon/fleetdeck", "FleetDeck repository")
	releaseStatusCheck.Flags().String("source-branch", "", "Development branch to compare")
	releaseStatusCheck.Flags().Bool("release-candidates", false, "Track numbered stable and candidate releases")
	securityCmd.AddCommand(releaseStatusCheck)
}
