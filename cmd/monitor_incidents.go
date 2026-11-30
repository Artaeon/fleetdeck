package cmd

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/spf13/cobra"
)

func incidentWindow(period string, now time.Time) (time.Time, time.Time, error) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch period {
	case "retained":
		return time.Time{}, now, nil
	case "day":
		return midnight.AddDate(0, 0, -1), midnight, nil
	case "week":
		return midnight.AddDate(0, 0, -7), midnight, nil
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("choose retained, day or week")
	}
}

func init() {
	var path, period, zone, target, id, registry string
	command := &cobra.Command{Use: "incidents", Short: "Report recorded monitor incidents and probe recoveries", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		file := path
		if file == "" {
			file = cfg.Monitoring.StateFile
		}
		if file == "" {
			return fmt.Errorf("configure monitoring.state_file or pass --state-file")
		}
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return fmt.Errorf("invalid report timezone")
		}
		from, until, err := incidentWindow(period, time.Now().In(loc))
		if err != nil {
			return err
		}
		state, err := monitor.LoadState(file)
		if err != nil {
			return err
		}
		if period == "retained" && state.History != nil {
			until = state.UpdatedAt.Add(time.Nanosecond)
			from = state.History.Since
			for _, e := range state.History.Events {
				if e.At.Before(from) {
					from = e.At
				}
			}
		}
		report, err := monitor.ReportIncidents(state, from, until, target, id)
		if err != nil {
			return err
		}
		e, found := report.SelectedProbe()
		if id != "" && !found {
			return fmt.Errorf("incident was not observed in the selected window")
		}
		output := struct {
			monitor.IncidentReport
			Registry *db.IncidentContext `json:"registry_context,omitempty"`
		}{IncidentReport: report}
		if registry != "" {
			if id == "" {
				return fmt.Errorf("--registry requires a single --incident")
			}
			if e.Project == "" || e.OpenedAt == nil {
				return fmt.Errorf("project binding or opening time is unavailable")
			}
			reader, err := db.OpenReadOnly(registry)
			if err != nil {
				return err
			}
			defer reader.Close()
			output.Registry, err = reader.IncidentContextAt(e.Project, e.Incident, *e.OpenedAt)
			if err != nil {
				return err
			}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(output)
	}}
	command.Flags().StringVar(&path, "state-file", "", "Monitor snapshot path (default from configuration)")
	command.Flags().StringVar(&period, "period", "retained", "retained, day (previous local date) or week (seven completed local dates)")
	command.Flags().StringVar(&zone, "timezone", "UTC", "IANA reporting timezone")
	command.Flags().StringVar(&target, "target", "", "Filter by exact monitor target")
	command.Flags().StringVar(&id, "incident", "", "Filter by exact incident ID")
	command.Flags().StringVar(&registry, "registry", "", "Optional read-only host registry for deployment and backup records at incident opening")
	monitorCmd.AddCommand(command)
}
