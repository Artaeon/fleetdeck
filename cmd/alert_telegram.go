package cmd

import (
	"fmt"
	"os/signal"
	"syscall"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/spf13/cobra"
)

func init() {
	var credential, views, state string
	var peer int64
	c := &cobra.Command{
		Use:   "telegram-commands",
		Short: "Answer private read-only Telegram queries from published security counts",
		Args:  cobra.NoArgs,
		// This process needs only the explicit bot credential and count files.
		PersistentPreRun: func(*cobra.Command, []string) {},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if credential == "" {
				return fmt.Errorf("an explicit Telegram credential is required")
			}
			bot, err := monitor.LoadTelegramProvider(credential)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, syscall.SIGINT)
			defer stop()
			return bot.ListenReadOnly(ctx, peer, views, state)
		},
	}
	c.Flags().StringVar(&credential, "telegram-config", "", "Private Telegram credential file")
	c.Flags().Int64Var(&peer, "reader-id", 0, "Numeric Telegram user ID enrolled for this private chat")
	c.Flags().StringVar(&views, "view-dir", "", "Directory of read-only aggregate report views")
	c.Flags().StringVar(&state, "state-file", "", "Private update checkpoint in a dedicated directory")
	alertCmd.AddCommand(c)
}
