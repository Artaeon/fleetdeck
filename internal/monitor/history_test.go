package monitor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadinessContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte(`{"writable":true}`))
		case "/blocked":
			w.Header().Set("Cf-Mitigated", "challenge")
			w.Write([]byte(`{"writable":true}`))
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/large":
			w.Write([]byte(strings.Repeat(" ", 65537) + `{"writable":true}`))
		case "/string":
			w.Write([]byte(`{"writable":"true"}`))
		case "/trailing":
			w.Write([]byte(`{"writable":true}{}`))
		default:
			w.Write([]byte("<html>login</html>"))
		}
	}))
	defer srv.Close()
	m := New(nil, nil, 1)
	target := Target{Name: "app", URL: srv.URL + "/login"}
	if !m.CheckOnce(target).Healthy {
		t.Fatal("existing status-only contract changed")
	}
	before := probeIdentity(target)
	target.RequireJSONTrue = "writable"
	if probeIdentity(target) == before {
		t.Fatal("different recovery contract shared an incident")
	}
	for _, path := range []string{"/ok", "/blocked", "/redirect", "/large", "/string", "/trailing", "/login"} {
		target.URL = srv.URL + path
		result := m.CheckOnce(target)
		if result.Healthy != (path == "/ok") || (path == "/blocked") != (result.HealthStatus() == "blocked") {
			t.Fatalf("%s: %+v", path, result)
		}
	}
}

func TestIncidentHistorySurvivesDeliveryRestartAndCheckpointFailure(t *testing.T) {
	target := Target{Name: "store", Project: "shop", Owner: "ops", RequireJSONTrue: "ready", URL: "https://private.invalid/private-route"}
	path := queuePath(t)
	snapshot := filepath.Join(t.TempDir(), "observations.json")
	provider := &retryProvider{name: "mail"}
	start := func() *Monitor {
		m := NewWithState([]Target{target}, []AlertProvider{provider}, 1, snapshot)
		if err := m.EnableDurableAlerts(path); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := start()
	at := time.Now().UTC()
	r := CheckResult{Target: target, CheckedAt: at, Error: "private-diagnostic", StatusCode: 503}
	m.record(r)
	m.record(r)
	if err := m.alerts.RetryPending(at); err != nil {
		t.Fatal(err)
	}
	if err := m.CloseAlerts(); err != nil {
		t.Fatal(err)
	}
	m = start()
	defer m.CloseAlerts()
	r.FailureKind = FailureCloudflareChallenge
	r.CheckedAt = at.Add(time.Millisecond)
	m.record(r)
	r.FailureKind = ""
	r.Error = ""
	r.Healthy = true
	r.StatusCode = 200
	r.CheckedAt = at.Add(2 * time.Millisecond)
	m.record(r)
	state, err := LoadState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ReportIncidents(state, at, at.Add(time.Minute), "store", "")
	if err != nil || report.Opened != 1 || report.Recovered != 1 || len(report.Events) != 3 || len(report.OpenAtSnapshot) != 0 {
		t.Fatalf("lost transitions: %+v %v", report, err)
	}
	for i, e := range report.Events {
		if e.Incident != report.Events[0].Incident || e.Kind != []string{"opened", "changed", "recovered"}[i] || e.Evidence != "json_readiness" || e.OpenedAt == nil || !e.OpenedAt.Equal(at) {
			t.Fatalf("incorrect transition %+v", e)
		}
	}
	data, _ := json.Marshal(report)
	if strings.Contains(string(data), "private-") {
		t.Fatal("report includes private probe data")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	r.Healthy = false
	r.CheckedAt = at.Add(time.Second)
	if err := m.alerts.Process(r); err == nil {
		t.Fatal("expected checkpoint error")
	}
	h, open := m.alerts.incidentSnapshot([]Target{target})
	if len(h.Events) != 3 || len(open) != 0 {
		t.Fatal("uncommitted transition published")
	}
}

func TestIncidentWindowDistinguishesMissingEvictedAndQuietEvidence(t *testing.T) {
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -1)
	s := &MonitorState{UpdatedAt: now}
	report, err := ReportIncidents(s, from, now, "", "")
	if err != nil || report.Coverage != "unavailable" {
		t.Fatal(report, err)
	}
	s.History = &IncidentHistory{Since: from}
	report, err = ReportIncidents(s, from, now, "", "")
	if err != nil || report.Coverage != "recorded_transitions" || len(report.Events) != 0 {
		t.Fatal(report, err)
	}
	am, err := NewDurableAlertManager(nil, 1, queuePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer am.Close()
	// Replay a full day of observations in a newly created test store.
	am.outbox.state.History.Since = from
	target := Target{Name: "long-outage", URL: "https://example.test/long"}
	r := CheckResult{Target: target, CheckedAt: from, StatusCode: 503}
	if err := am.Process(r); err != nil {
		t.Fatal(err)
	}
	other := Target{Name: "other", URL: "https://example.test/other"}
	r.Target = other
	for i := 0; i < maxHistoryEvents+1; i++ {
		r.Healthy = i%2 == 1
		r.CheckedAt = from.Add(time.Duration(i+1) * time.Second)
		am.process(r)
	}
	s.History, s.OpenIncidents = am.incidentSnapshot([]Target{target, other})
	report, err = ReportIncidents(s, from, now, "long-outage", "")
	if err != nil || report.Coverage != "partial" || len(report.Events) != 0 || len(report.OpenAtSnapshot) != 1 || len(s.History.Events) != maxHistoryEvents {
		t.Fatal(report, err)
	}
	other.URL += "/replacement"
	_, open := am.incidentSnapshot([]Target{other})
	if len(open) != 0 {
		t.Fatal("new probe inherited old incident")
	}
}

func TestSlowInitialCheckDoesNotBlockOtherTargetsOrShutdown(t *testing.T) {
	slowStarted := make(chan struct{})
	fastDone := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(slowStarted); <-r.Context().Done() }))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(fastDone) }))
	defer fast.Close()
	m := New([]Target{{Name: "slow", URL: slow.URL, Timeout: time.Minute, Interval: time.Hour}, {Name: "fast", URL: fast.URL, Interval: time.Hour}}, nil, 1)
	m.Start(context.Background())
	defer m.Stop()
	for _, ch := range []chan struct{}{slowStarted, fastDone} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("another target blocked this probe")
		}
	}
}

func TestQuietRestartReportsTheObservationGap(t *testing.T) {
	path := queuePath(t)
	target := Target{Name: "quiet", URL: "https://example.test/health", Interval: time.Minute, Timeout: 10 * time.Second}
	first := time.Now().UTC().Add(-2 * time.Hour)
	times := []time.Time{first, first.Add(2 * time.Hour)}
	for _, at := range times {
		am, err := NewDurableAlertManager(nil, 2, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := am.Process(CheckResult{Target: target, CheckedAt: at, Healthy: true}); err != nil {
			t.Fatal(err)
		}
		h, _ := am.incidentSnapshot([]Target{target})
		if err := am.Close(); err != nil {
			t.Fatal(err)
		}
		if at.Equal(first) {
			continue
		}
		report, err := ReportIncidents(&MonitorState{UpdatedAt: at, History: h}, first.Add(time.Hour), at, "quiet", "")
		if err != nil || report.Coverage != "partial" || len(report.Gaps) != 1 || !report.Gaps[0].From.Equal(first.Add(time.Hour)) || !report.Gaps[0].Until.Equal(at) || report.Opened+report.Recovered != 0 {
			t.Fatal(report, err)
		}
	}
}
