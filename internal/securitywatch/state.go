package securitywatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

type delivery struct {
	Digest      string        `json:"digest"`
	Alerted     bool          `json:"alerted"`
	Last        *noticeCounts `json:"last,omitempty"`
	Destination string        `json:"destination,omitempty"`
}
type State struct {
	Version    int                 `json:"version"`
	Report     Report              `json:"report"`
	Deliveries map[string]delivery `json:"deliveries"`
	History    []Observation       `json:"history,omitempty"`
}

func Load(path string) (State, error) {
	state := State{Version: 1, Deliveries: map[string]delivery{}}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4<<20 {
		return state, fmt.Errorf("security state must be a private regular file under 4 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if json.Unmarshal(data, &state) != nil || state.Version != 1 {
		return state, fmt.Errorf("invalid security watcher state")
	}
	if state.Deliveries == nil {
		state.Deliveries = map[string]delivery{}
	}
	return state, nil
}
func Save(path string, state State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return deliverystate.Write(path, state, 4<<20)
}

type noticeCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Unknown  int `json:"unknown"`
}

func noticeTotals(r Report) noticeCounts {
	_, _, unknown := r.Counts()
	n := noticeCounts{Unknown: unknown}
	ids := map[string]bool{}
	for _, image := range r.Images {
		for _, f := range image.Findings {
			if f.ID != "" && f.ID != "unsupported_os_release" {
				ids[f.ID] = ids[f.ID] || strings.EqualFold(f.Severity, "critical")
			}
		}
	}
	for _, critical := range ids {
		if critical {
			n.Critical++
		} else {
			n.High++
		}
	}
	return n
}
func changeNote(old, now noticeCounts, lang string) string {
	format := "Since the previous notification\nDistinct vulnerabilities · critical %d → %d, high %d → %d. Incomplete checks %d → %d."
	if lang == "de" {
		format = "Seit der letzten Meldung\nUnterschiedliche Schwachstellen · kritisch %d → %d, hoch %d → %d. Unvollständige Prüfungen %d → %d."
	}
	return fmt.Sprintf(format, old.Critical, now.Critical, old.High, now.High, old.Unknown, now.Unknown)
}

// Only explicit observations can close a notification. Older or incomplete
// producers may omit a status or supply an enum this binary does not know.
func notificationEvidence(r Report) Report {
	normalize := func(c *Check, allowed ...string) {
		if c.Status == "unknown" {
			return
		}
		for _, s := range allowed {
			if c.Status == s {
				return
			}
		}
		c.Status = "unknown"
		c.Code = "status_unverified"
	}
	normalize(&r.Release, "up_to_date", "update_available")
	normalize(&r.Host, "up_to_date", "update_available", "not_applicable")
	normalize(&r.Inventory, "checked")
	r.Images = append([]Image(nil), r.Images...)
	for i := range r.Images {
		if r.Images[i].Status != "checked" {
			r.Images[i].Status = "unknown"
		}
	}
	return r
}

// Notify advances each provider's digest only on successful delivery. Failed
// providers retry at the next scheduled run without repeating successful ones.
func Notify(state *State, report Report, label string, providers []monitor.AlertProvider) error {
	if state.Deliveries == nil {
		state.Deliveries = map[string]delivery{}
	}
	report = notificationEvidence(report)
	digest, err := report.EvidenceDigest()
	if err != nil {
		return err
	}
	critical, warning, unknown := report.Counts()
	active := critical+warning+unknown > 0
	level := "info"
	if critical > 0 {
		level = "critical"
	} else if warning+unknown > 0 {
		level = "warning"
	}
	destinations, err := monitor.BindProviders(providers)
	if err != nil {
		return err
	}
	totals := noticeTotals(report)
	failures := 0
	for _, provider := range providers {
		previous := state.Deliveries[provider.Name()]
		if previous.Destination != "" && previous.Destination != destinations[provider.Name()] {
			previous = delivery{}
		}
		if previous.Digest == digest {
			continue
		}
		if active || previous.Alerted {
			title, message := operatorSummary(report, os.Getenv("FLEETDECK_ALERT_LANGUAGE"))
			if previous.Last != nil {
				message += "\n\n" + changeNote(*previous.Last, totals, os.Getenv("FLEETDECK_ALERT_LANGUAGE"))
			}
			if provider.Send(monitor.Alert{Language: os.Getenv("FLEETDECK_ALERT_LANGUAGE"), Level: level, Title: title, Message: message, Target: label, Timestamp: report.CheckedAt}) != nil {
				failures++
				continue
			}
		}
		last := previous.Last
		if active || previous.Alerted {
			last = &totals
		}
		state.Deliveries[provider.Name()] = delivery{Digest: digest, Alerted: active, Last: last, Destination: destinations[provider.Name()]}
	}
	state.Record(report)
	if failures > 0 {
		return fmt.Errorf("security notification delivery failed for %d channel(s); pending deliveries will retry", failures)
	}
	return nil
}
