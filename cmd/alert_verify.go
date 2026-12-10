package cmd

import (
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/fleetdeck/fleetdeck/internal/notify"
	"github.com/spf13/cobra"
	"os"
)

// Verify the same provider configuration without creating a queue, contacting
// providers or emitting identifiers for people, accounts or destinations.
var alertVerify = &cobra.Command{Use: "check-config", Short: "Validate notification configuration locally without sending", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
	p, e := alertProviders(cmd)
	if e != nil {
		return e
	}
	if _, e = monitor.BindProviders(p); e != nil {
		return e
	}
	if file := os.Getenv("FLEETDECK_ALERT_POLICY"); file != "" {
		if _, e := notify.LoadAccessPolicy(file); e != nil {
			return e
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%d validated channels; no delivery attempted\n", len(p))
	return nil
}}

func init() {
	alertVerify.Flags().String("smtp-config", "", "Private SMTP configuration")
	alertVerify.Flags().String("telegram-config", "", "Private Telegram configuration")
	alertCmd.AddCommand(alertVerify)
}
