package cmd

import (
	"errors"
	"io"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/releasejob"
	"github.com/spf13/cobra"
)

var releaseStatusCmd = &cobra.Command{
	Use:   "status -",
	Short: "Read a terminal maintenance receipt without executing a job",
	Args:  cobra.ExactArgs(1),
	PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
		var err error
		cfg, err = config.Load(cfgFile)
		return err
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		if args[0] != "-" {
			return errors.New("release status only reads a bounded selector from stdin")
		}
		query, err := releasejob.DecodeStatus(cmd.InOrStdin())
		if err != nil {
			return err
		}
		database, err := db.OpenReadOnly(cfg.DBPath())
		if err != nil {
			return err
		}
		defer database.Close()
		receipt, err := database.MaintenanceReceipt(cmd.Context(), query)
		if err != nil {
			return err
		}
		_, err = io.WriteString(cmd.OutOrStdout(), string(receipt)+"\n")
		return err
	},
}
