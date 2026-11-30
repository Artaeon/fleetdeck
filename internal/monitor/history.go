package monitor

import (
	"fmt"
	"regexp"
	"sort"
	"time"
)

const maxHistoryEvents = 256
const maxObservationGaps = 128

var incidentID = regexp.MustCompile(`^FD-[0-9a-f]{12}$`)

// IncidentEvent contains operator labels and probe observations only. Alert
// bodies, raw HTTP errors, URLs and notification recipients stay private.
type IncidentProbe struct {
	Incident string     `json:"incident"`
	Target   string     `json:"target"`
	Project  string     `json:"project,omitempty"`
	Owner    string     `json:"owner,omitempty"`
	OpenedAt *time.Time `json:"opened_at,omitempty"`
}
type IncidentEvent struct {
	IncidentProbe
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	Evidence   string    `json:"evidence"`
	HTTPStatus int       `json:"http_status,omitempty"`
	At         time.Time `json:"at"`
}

func incidentProbe(t Target, state *targetState) IncidentProbe {
	return IncidentProbe{Incident: state.Incident, Target: t.Name, Project: t.Project, Owner: t.Owner, OpenedAt: state.OpenedAt}
}

func (p IncidentProbe) valid() bool {
	return incidentID.MatchString(p.Incident) && len(p.Target) > 0 && len(p.Target) <= 100 &&
		(p.Owner == "" || channelName.MatchString(p.Owner)) && (p.Project == "" || channelName.MatchString(p.Project))
}

type ObservationGap struct {
	Target string    `json:"target"`
	From   time.Time `json:"from"`
	Until  time.Time `json:"until_exclusive"`
}
type IncidentHistory struct {
	Gaps             []ObservationGap `json:"gaps,omitempty"`
	Since            time.Time        `json:"since"`
	DiscardedThrough *time.Time       `json:"discarded_through,omitempty"`
	Events           []IncidentEvent  `json:"events"`
}

func (h IncidentHistory) valid() bool {
	if h.Since.IsZero() || len(h.Events) > maxHistoryEvents || len(h.Gaps) > maxObservationGaps {
		return false
	}
	for _, g := range h.Gaps {
		if g.Target == "" || len(g.Target) > 100 || g.From.IsZero() || !g.From.Before(g.Until) {
			return false
		}
	}
	for _, e := range h.Events {
		if !e.IncidentProbe.valid() || e.At.IsZero() {
			return false
		}
		if e.Kind != "opened" && e.Kind != "changed" && e.Kind != "recovered" {
			return false
		}
		if e.Status != "healthy" && e.Status != "blocked" && e.Status != "unhealthy" {
			return false
		}
		if (e.Kind == "recovered") != (e.Status == "healthy") || (e.Evidence != "http_status" && e.Evidence != "json_readiness") {
			return false
		}
	}
	return true
}

// Published histories are immutable. A snapshot reader or a failed outbox
// checkpoint can keep its previous version while the next transition is added.
func (h IncidentHistory) drop(n int) *IncidentHistory {
	for _, e := range h.Events[:n] {
		if h.DiscardedThrough == nil || e.At.After(*h.DiscardedThrough) {
			at := e.At
			h.DiscardedThrough = &at
		}
	}
	h.Events = h.Events[n:]
	return &h
}

func (h IncidentHistory) withGap(g ObservationGap) *IncidentHistory {
	if len(h.Gaps) == maxObservationGaps {
		through := h.Gaps[0].Until
		if h.DiscardedThrough == nil || through.After(*h.DiscardedThrough) {
			h.DiscardedThrough = &through
		}
		h.Gaps = h.Gaps[1:]
	}
	updated := make([]ObservationGap, len(h.Gaps), len(h.Gaps)+1)
	copy(updated, h.Gaps)
	h.Gaps = append(updated, g)
	return &h
}

func (am *AlertManager) recordTransition(r CheckResult, state *targetState, kind string) {
	if am.outbox == nil || r.Notification != nil || !incidentID.MatchString(state.Incident) || r.CheckedAt.IsZero() {
		return
	}
	h := *am.outbox.state.History
	if len(h.Events) == maxHistoryEvents {
		h = *h.drop(1)
	}
	events := make([]IncidentEvent, len(h.Events), len(h.Events)+1)
	copy(events, h.Events)
	evidence := "http_status"
	if r.Target.RequireJSONTrue != "" {
		evidence = "json_readiness"
	}
	h.Events = append(events, IncidentEvent{IncidentProbe: incidentProbe(r.Target, state), Kind: kind, Status: r.HealthStatus(), Evidence: evidence, HTTPStatus: r.StatusCode, At: r.CheckedAt.UTC()})
	am.outbox.state.History = &h
}

func (am *AlertManager) incidentSnapshot(targets []Target) (*IncidentHistory, []IncidentProbe) {
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.outbox == nil {
		return nil, nil
	}
	open := []IncidentProbe{}
	for _, t := range targets {
		s := am.states[t.Name]
		if s != nil && s.AlertedStatus != "" && incidentID.MatchString(s.Incident) && s.ProbeIdentity == probeIdentity(t) {
			open = append(open, incidentProbe(t, s))
		}
	}
	return am.outbox.state.History, open
}

type IncidentCounts struct {
	Opened    int `json:"opened"`
	Recovered int `json:"recovered"`
}
type IncidentReport struct {
	*IncidentCounts
	Gaps             []ObservationGap `json:"observed_gaps"`
	OpenAtSnapshot   []IncidentProbe  `json:"open_at_snapshot"`
	From             time.Time        `json:"from"`
	Until            time.Time        `json:"until_exclusive"`
	SnapshotAt       time.Time        `json:"snapshot_at"`
	Coverage         string           `json:"coverage"`
	RecordingSince   *time.Time       `json:"recording_since,omitempty"`
	DiscardedThrough *time.Time       `json:"discarded_through,omitempty"`
	Events           []IncidentEvent  `json:"events"`
}

// Report recorded transitions in [from, until). Coverage describes available
// history, not continuous observation or a measured availability percentage.
func ReportIncidents(state *MonitorState, from, until time.Time, target, incident string) (IncidentReport, error) {
	report := IncidentReport{From: from, Until: until, SnapshotAt: state.UpdatedAt, Coverage: "unavailable", Events: []IncidentEvent{}}
	if !from.Before(until) {
		return report, fmt.Errorf("invalid incident report period")
	}
	h := state.History
	if h == nil {
		return report, nil
	}
	if !h.valid() || state.UpdatedAt.IsZero() || state.UpdatedAt.After(time.Now().Add(time.Minute)) {
		return report, fmt.Errorf("invalid incident snapshot")
	}
	if len(state.OpenIncidents) > 4096 {
		return report, fmt.Errorf("invalid active incident count")
	}
	report.OpenAtSnapshot = []IncidentProbe{}
	for _, p := range state.OpenIncidents {
		if !p.valid() {
			return report, fmt.Errorf("invalid active incident")
		}
		if (target == "" || target == p.Target) && (incident == "" || incident == p.Incident) {
			report.OpenAtSnapshot = append(report.OpenAtSnapshot, p)
		}
	}
	report.RecordingSince = &h.Since
	report.DiscardedThrough = h.DiscardedThrough
	report.Coverage = "recorded_transitions"
	if h.Since.After(from) || (h.DiscardedThrough != nil && !h.DiscardedThrough.Before(from)) || state.UpdatedAt.Add(time.Nanosecond).Before(until) {
		report.Coverage = "partial"
	}
	report.IncidentCounts = &IncidentCounts{}
	report.Gaps = []ObservationGap{}
	includeGap := func(g ObservationGap) {
		if !g.From.Before(until) || !from.Before(g.Until) || (target != "" && target != g.Target) {
			return
		}
		if g.From.Before(from) {
			g.From = from
		}
		if g.Until.After(until) {
			g.Until = until
		}
		report.Gaps = append(report.Gaps, g)
		report.Coverage = "partial"
	}
	for _, g := range h.Gaps {
		includeGap(g)
	}
	// A second target can continue to publish while this one has gone silent.
	for _, t := range state.Targets {
		r, ok := state.Results[t.Name]
		if !ok || r.CheckedAt.IsZero() || r.Target.Name != t.Name || probeIdentity(r.Target) != probeIdentity(t) {
			continue
		}
		allowance, err := staleThreshold(t)
		if err != nil {
			return report, err
		}
		start := r.CheckedAt.Add(allowance)
		if start.Before(state.UpdatedAt) {
			includeGap(ObservationGap{Target: t.Name, From: start, Until: state.UpdatedAt})
		}
	}

	for _, e := range h.Events {
		if e.At.Before(from) || !e.At.Before(until) || (target != "" && target != e.Target) || (incident != "" && incident != e.Incident) {
			continue
		}
		switch e.Kind {
		case "opened":
			report.Opened++
		case "recovered":
			report.Recovered++
		}
		report.Events = append(report.Events, e)
	}
	if len(report.Events) == 0 && len(report.Gaps) == 0 && (!h.Since.Before(until) || state.UpdatedAt.Before(from)) {
		report.Coverage = "unavailable"
		report.IncidentCounts = nil
	}
	sort.SliceStable(report.Events, func(i, j int) bool { return report.Events[i].At.Before(report.Events[j].At) })
	return report, nil
}

// SelectedProbe returns the project binding for a report filtered to a single incident.
func (r IncidentReport) SelectedProbe() (IncidentProbe, bool) {
	if len(r.Events) > 0 {
		return r.Events[0].IncidentProbe, true
	}
	if len(r.OpenAtSnapshot) > 0 {
		return r.OpenAtSnapshot[0], true
	}
	return IncidentProbe{}, false
}
