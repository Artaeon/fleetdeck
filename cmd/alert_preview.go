package cmd

import (
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/hostguard"
	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/fleetdeck/fleetdeck/internal/notify"
	"github.com/spf13/cobra"
)

// This command deliberately skips configuration, audit and provider setup.
// The same body, email template and Telegram formatter run in production.
func init() {
	var lang, format, scenario string
	preview := &cobra.Command{Use: "preview", Short: "Render a synthetic notification offline", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {}, RunE: func(cmd *cobra.Command, args []string) error {
		if lang != "de" && lang != "en" {
			return fmt.Errorf("choose en or de")
		}
		v := hostguard.Report{}
		switch scenario {
		case "port":
			v.Opened = []string{"example"}
		case "access":
			v.Changed = []string{"example"}
		case "blocked":
			v.Banned = 1
		case "incomplete":
			v.Banned = -1
			v.Unknown = []string{"example"}
		case "recovery", "ssh", "monitoring", "restore":
		default:
			return fmt.Errorf("unknown example")
		}
		_, a := v.Alert("Demo", lang, time.Now().UTC())
		if demo := notify.Example(scenario, lang, a.Timestamp); demo != nil {
			a = *demo
		}
		a.Incident = "FD-example"
		switch format {
		case "email":
			return monitor.WriteAlertHTML(cmd.OutOrStdout(), a)
		case "telegram":
			return monitor.WriteTelegramPreview(cmd.OutOrStdout(), lang, a)
		default:
			return fmt.Errorf("choose email or telegram")
		}
	}}
	preview.Flags().StringVar(&lang, "language", "en", "en or de")
	preview.Flags().StringVar(&scenario, "scenario", "port", "ssh, monitoring, restore, port, access, blocked, incomplete or recovery")
	preview.Flags().StringVar(&format, "format", "email", "email HTML or Telegram JSON")
	alertCmd.AddCommand(preview)
}
