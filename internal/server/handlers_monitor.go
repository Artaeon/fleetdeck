package server

import (
	"net/http"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

func (s *Server) handleMonitorStatus(w http.ResponseWriter, r *http.Request) {
	// The path comes only from operator configuration, never an HTTP parameter.
	path := s.cfg.Monitoring.StateFile
	if path == "" {
		writeJSON(w, map[string]any{"configured": false, "targets": []monitor.CheckSummary{}})
		return
	}
	state, err := monitor.LoadState(path)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Monitoring state is unavailable. Current health is unknown.")
		return
	}
	summaries, err := monitor.Summarize(state, time.Now())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Monitoring state is invalid. Current health is unknown.")
		return
	}
	// History failure must not hide valid current probe results.
	until := state.UpdatedAt.Add(time.Nanosecond)
	history, err := monitor.ReportIncidents(state, until.AddDate(0, 0, -7), until, "", "")
	if err != nil {
		history = monitor.IncidentReport{Coverage: "unavailable"}
	}
	writeJSON(w, map[string]any{"configured": true, "targets": summaries, "incidents": history})
}

func (s *Server) handleIncident(w http.ResponseWriter, r *http.Request) {
	state, err := monitor.LoadState(s.cfg.Monitoring.StateFile)
	if err != nil {
		writeError(w, 503, "Incident history unavailable")
		return
	}
	report, err := monitor.ReportIncidents(state, time.Time{}, time.Now().Add(time.Nanosecond), "", r.PathValue("incident"))
	if err != nil {
		writeError(w, 503, "Incident history invalid")
		return
	}
	e, found := report.SelectedProbe()
	if !found {
		writeError(w, 404, "Incident is outside retained history")
		return
	}
	if e.Project == "" || e.OpenedAt == nil {
		writeError(w, 409, "Project binding or incident opening time unavailable")
		return
	}
	if r.Method == http.MethodPost {
		actor := "admin-token"
		if entry, ok := r.Context().Value(operatorKey{}).(sessionEntry); ok && entry.subject != "" {
			actor = entry.subject
		}
		if err := s.db.RecordIncidentAction(e.Project, e.Incident, *e.OpenedAt, r.PathValue("action"), actor); err != nil {
			writeError(w, 409, "Could not record this operator milestone")
			return
		}
	}
	detail, err := s.db.IncidentContextAt(e.Project, e.Incident, *e.OpenedAt)
	if err != nil {
		writeError(w, 409, "Incident registry context unavailable")
		return
	}
	writeJSON(w, detail)
}
