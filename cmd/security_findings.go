package cmd

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/securitywatch"
	"github.com/spf13/cobra"
)

// Read the last private observation without contacting Docker, registries or the network.
func init() {
	var path, project, metadataPath, kevFile string
	c := &cobra.Command{Use: "findings", Short: "Show private service findings and package evidence from a saved security check", Args: cobra.NoArgs,
		PersistentPreRun: func(*cobra.Command, []string) {},
		RunE: func(cmd *cobra.Command, _ []string) error {
			state, err := securitywatch.Load(path)
			if err != nil {
				return err
			}
			if state.Report.CheckedAt.IsZero() {
				return fmt.Errorf("no completed security observation in the state file")
			}
			containers := []securitywatch.Container{}
			observed := map[string]bool{}
			for _, v := range state.Report.Containers {
				if project == "" || v.Project == project {
					containers = append(containers, v)
					observed[v.ImageID] = true
				}
			}
			images := []securitywatch.Image{}
			for _, v := range state.Report.Images {
				if project == "" || observed[v.ID] {
					images = append(images, v)
				}
			}
			cases := []securitywatch.ServiceCase{}
			for _, v := range state.Cases {
				if project == "" || v.Project == project {
					cases = append(cases, v)
				}
			}
			var meta securitywatch.TriageMetadata
			if metadataPath != "" {
				meta, err = securitywatch.ReadTriageMetadata(metadataPath)
				if err != nil {
					return err
				}
			}
			var kevSource *securitywatch.KEVSource
			if kevFile != "" {
				meta.KEV, kevSource, err = securitywatch.ReadKEV(kevFile)
				if err != nil {
					return err
				}
			}
			now := time.Now().UTC()
			actions, top := securitywatch.Prioritize(containers, images, meta, now)
			age := now.Sub(state.Report.CheckedAt)
			output := map[string]any{"scanner": state.Report.Scanner, "kev_catalog": kevSource, "generated_at": now, "observation_stale": age < 0 || age > 26*time.Hour, "top_actions": top, "actions": actions, "checked_at": state.Report.CheckedAt, "inventory": state.Report.Inventory, "images": images, "containers": containers, "service_cases": cases, "service_cases_limited": state.CasesLimited}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(output)
		}}
	c.Flags().StringVar(&path, "state-file", "", "Private security check state file")
	c.Flags().StringVar(&kevFile, "kev-file", "", "Local copy of the CISA Known Exploited Vulnerabilities JSON catalog")
	c.Flags().StringVar(&metadataPath, "triage-file", "", "Private JSON service ownership and dated finding exceptions")
	c.Flags().StringVar(&project, "project", "", "Filter by the exact Compose project label")
	_ = c.MarkFlagRequired("state-file")
	securityCmd.AddCommand(c)
}
