package monitor

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"
)

// AlertProvider sends notifications when health state changes.
type AlertProvider interface {
	Send(alert Alert) error
	Name() string
}

// Alert represents a notification about a health state change.
type Alert struct {
	Incident  string    `json:"incident,omitempty"`
	Level     string    `json:"level"` // "info", "warning", "critical"
	Title     string    `json:"title"`
	Message   string    `json:"message"`
	Target    string    `json:"target"`
	Timestamp time.Time `json:"timestamp"`
}

// targetState tracks consecutive check outcomes for a single target.
type targetState struct {
	LastObserved        *time.Time `json:"last_observed,omitempty"`
	OpenedAt            *time.Time `json:"opened_at,omitempty"`
	Incident            string     `json:"incident,omitempty"`
	ProbeIdentity       string     `json:"probe_identity,omitempty"`
	ConsecutiveFailures int
	ConsecutiveStatus   int
	PendingStatus       string
	AlertedStatus       string
}

// AlertManager decides when to fire alerts based on state transitions. It only
// alerts when a target crosses the failure threshold (healthy -> unhealthy) or
// recovers (unhealthy -> healthy), not on every individual check.
type AlertManager struct {
	providers        []AlertProvider
	failureThreshold int
	states           map[string]*targetState
	mu               sync.Mutex
	outbox           *alertOutbox
}

// NewAlertManager creates an AlertManager. failureThreshold is the number of
// consecutive failures required before an unhealthy alert is sent.
func NewAlertManager(providers []AlertProvider, failureThreshold int) *AlertManager {
	if failureThreshold < 1 {
		failureThreshold = 1
	}
	return &AlertManager{
		providers:        providers,
		failureThreshold: failureThreshold,
		states:           make(map[string]*targetState),
	}
}

// Process evaluates a check result and sends alerts on state transitions.
func (am *AlertManager) Process(result CheckResult) error {
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.outbox == nil {
		am.process(result)
		return nil
	}
	previous := cloneAlertStates(am.states)
	pending := len(am.outbox.state.Pending)
	history := am.outbox.state.History
	prior := am.states[result.Target.Name]
	if prior != nil && prior.ProbeIdentity == probeIdentity(result.Target) && prior.LastObserved != nil && result.Notification == nil {
		allowance, err := staleThreshold(result.Target)
		if err == nil && result.CheckedAt.Sub(*prior.LastObserved) > allowance {
			am.outbox.state.History = history.withGap(ObservationGap{Target: result.Target.Name, From: prior.LastObserved.Add(allowance), Until: result.CheckedAt.UTC()})
		}
	}
	am.process(result)
	if result.Notification == nil && !result.CheckedAt.IsZero() {
		at := result.CheckedAt.UTC()
		am.states[result.Target.Name].LastObserved = &at
	}
	if err := am.saveOutbox(); err != nil {
		am.states = previous
		am.outbox.state.History = history
		am.outbox.state.Pending = am.outbox.state.Pending[:pending]
		return err
	}
	return nil
}

func (am *AlertManager) process(result CheckResult) {
	identity := probeIdentity(result.Target)
	state, exists := am.states[result.Target.Name]
	if !exists || state.ProbeIdentity != identity {
		// Names can be reused for a different endpoint. Legacy unbound state
		// cannot establish that a previous incident belongs to this probe.
		state = &targetState{ProbeIdentity: identity}
		am.states[result.Target.Name] = state
	}

	status := result.HealthStatus()
	if status == "healthy" {
		wasUnhealthy := state.AlertedStatus != ""
		incident := state.Incident
		if wasUnhealthy {
			am.recordTransition(result, state, "recovered")
		}
		*state = targetState{ProbeIdentity: identity}

		if wasUnhealthy {
			am.sendResult(result, Alert{
				Incident:  incident,
				Level:     "info",
				Title:     fmt.Sprintf("%s recovered", result.Target.Name),
				Message:   fmt.Sprintf("%s is healthy again (status %d, %s)", result.Target.Name, result.StatusCode, result.ResponseTime),
				Target:    result.Target.Name,
				Timestamp: result.CheckedAt,
			})
		}
		return
	}

	// Unhealthy check.
	if state.ConsecutiveFailures < am.failureThreshold {
		state.ConsecutiveFailures++
	}
	if state.PendingStatus != status {
		state.PendingStatus = status
		state.ConsecutiveStatus = 0
	}
	if state.ConsecutiveStatus < am.failureThreshold {
		state.ConsecutiveStatus++
	}

	// Mixed failures must still alert. Once an incident is open, require a
	// stable new diagnosis before changing its severity, to avoid flapping.
	if state.ConsecutiveFailures >= am.failureThreshold && state.AlertedStatus != status &&
		(state.AlertedStatus == "" || state.ConsecutiveStatus >= am.failureThreshold) {
		kind := "changed"
		if state.AlertedStatus == "" {
			kind = "opened"
			at := result.CheckedAt.UTC()
			state.OpenedAt = &at
		}
		if state.Incident == "" {
			sum := sha256.Sum256([]byte(result.Target.Name + "/" + identity + "/" + result.CheckedAt.UTC().Format(time.RFC3339Nano)))
			state.Incident = fmt.Sprintf("FD-%x", sum[:6])
		}
		state.AlertedStatus = status
		am.recordTransition(result, state, kind)
		if status == "blocked" {
			am.sendResult(result, Alert{
				Incident:  state.Incident,
				Level:     "warning",
				Title:     fmt.Sprintf("%s health check blocked", result.Target.Name),
				Message:   "Cloudflare returned a browser challenge. Application health is unknown. Check the protected origin or an authenticated health endpoint.",
				Target:    result.Target.Name,
				Timestamp: result.CheckedAt,
			})
			return
		}

		errMsg := result.Error
		if result.FailureKind == FailureReadiness {
			errMsg = "application readiness was not confirmed"
		} else if errMsg != "" {
			// Transport errors may contain a target URL, redirect token or headers.
			// Keep diagnostic detail local; external channels receive a fixed cause.
			errMsg = "health request failed; inspect the private monitor state"
		} else {
			errMsg = fmt.Sprintf("status %d", result.StatusCode)
		}

		am.sendResult(result, Alert{
			Incident:  state.Incident,
			Level:     "critical",
			Title:     fmt.Sprintf("%s is down", result.Target.Name),
			Message:   fmt.Sprintf("%s failed %d consecutive checks: %s. Check the application and its upstream health.", result.Target.Name, state.ConsecutiveFailures, errMsg),
			Target:    result.Target.Name,
			Timestamp: result.CheckedAt,
		})
	}
}

// A caller may supply local, pre-reviewed copy for its own probe. The
// threshold, incident identity and recipient binding still use the same outbox.
func (am *AlertManager) sendResult(result CheckResult, alert Alert) {
	if text := result.Notification; text != nil {
		alert.Level, alert.Title, alert.Message = text.Level, text.Title, text.Message
	}
	am.send(alert)
}

func probeIdentity(target Target) string {
	method, status := target.Method, target.ExpectedStatus
	if method == "" {
		method = http.MethodGet
	}
	if status == 0 {
		status = http.StatusOK
	}
	// Bind identity without copying potentially sensitive URLs into the outbox.
	data, _ := json.Marshal(struct {
		URL, Method string
		Status      int
	}{target.URL, method, status})
	// Preserve existing identities for probes with their original status-only contract.
	projectBinding := target.Project
	if projectBinding == target.Name {
		projectBinding = ""
	}
	if target.RequireJSONTrue != "" || projectBinding != "" {
		data, _ = json.Marshal([]string{string(data), projectBinding, target.RequireJSONTrue})
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// send dispatches an alert to all configured providers.
func (am *AlertManager) send(alert Alert) {
	if am.outbox != nil {
		if len(am.providers) > 0 {
			delivery := make(map[string]alertDelivery, len(am.providers))
			for _, p := range am.providers {
				delivery[p.Name()] = alertDelivery{}
			}
			queuedAt := time.Now().UTC()
			am.outbox.state.Pending = append(am.outbox.state.Pending, queuedAlert{QueuedAt: &queuedAt, Alert: alert, Channels: delivery})
		}
		return
	}
	for _, p := range am.providers {
		// Best-effort delivery; don't let one failing provider block others.
		if err := p.Send(alert); err != nil {
			fmt.Fprintf(os.Stderr, "alert provider %s failed; delivery was not persisted\n", p.Name())
		}
	}
}
