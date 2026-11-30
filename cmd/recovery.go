package cmd

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/recovery"
	"github.com/spf13/cobra"
)

func init() {
	group := &cobra.Command{Use: "recovery", Short: "Assess application recovery objectives", PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		var err error
		cfg, err = config.Load(cfgFile)
		return err
	}}
	var source, restored string
	var record bool
	assess := &cobra.Command{Use: "assess PROJECT", Short: "Compare primary acknowledgements with independent standby observations", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		project := args[0]
		o, ok := cfg.Recovery.Projects[project]
		if !ok {
			return fmt.Errorf("no recovery objective for project")
		}
		var e recovery.Evidence
		if err := recovery.ReadJSON(source, &e.Source); err != nil {
			return err
		}
		if err := recovery.ReadJSON(restored, &e.Restored); err != nil {
			return err
		}
		now := time.Now()
		result, err := recovery.Assess(project, o, e, now)
		if err != nil {
			return err
		}
		if record {
			if err = cfg.Recovery.Record(project, e, now); err != nil {
				return err
			}
		}
		if err = json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
			return err
		}
		if result.Status != "passed" {
			return fmt.Errorf("recovery objective %s", result.Status)
		}
		return nil
	}}
	assess.Flags().StringVar(&source, "source", "", "Private primary evidence JSON")
	assess.Flags().StringVar(&restored, "restored", "", "Private standby evidence JSON")
	assess.Flags().BoolVar(&record, "record", false, "Save this measured drill for later reporting")
	report := &cobra.Command{Use: "report [PROJECT]", Short: "Show configured targets and last observed outcomes", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		now := time.Now()
		enc := json.NewEncoder(cmd.OutOrStdout())
		if len(args) == 0 {
			return enc.Encode(cfg.Recovery.Reports(now))
		}
		if _, ok := cfg.Recovery.Projects[args[0]]; !ok {
			return fmt.Errorf("no recovery objective for project")
		}
		return enc.Encode(cfg.Recovery.Report(args[0], now))
	}}
	group.AddCommand(assess, report)
	rootCmd.AddCommand(group)
}
