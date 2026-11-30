package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/fleetdeck/fleetdeck/internal/securitywatch"
	"github.com/spf13/cobra"
)

// Read the last private observation without contacting Docker, registries or the network.
func init() {
	var path, project string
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
			output := map[string]any{"checked_at": state.Report.CheckedAt, "inventory": state.Report.Inventory, "images": images, "containers": containers, "service_cases": cases, "service_cases_limited": state.CasesLimited}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(output)
		}}
	c.Flags().StringVar(&path, "state-file", "", "Private security check state file")
	c.Flags().StringVar(&project, "project", "", "Filter by the exact Compose project label")
	_ = c.MarkFlagRequired("state-file")
	securityCmd.AddCommand(c)
}
