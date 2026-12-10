package securitywatch

import (
	"strings"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

func TestNotificationsIgnoreContainerReplacementAndHealthyInventory(t *testing.T) {
	p := &provider{name: "telegram"}
	s := State{Version: 1}
	r := Report{CheckedAt: time.Now(), Release: Check{Status: "up_to_date"}, Host: Check{Status: "up_to_date"}, Inventory: Check{Status: "checked", Count: 1},
		Images:     []Image{{ID: "image-a", Status: "checked", Findings: []Finding{{ID: "CVE-example", Severity: "high"}}}},
		Containers: []Container{{ID: "old-container", ImageID: "image-a", Findings: []Finding{{ID: "root", Severity: "warning"}, {ID: "privileged", Severity: "critical"}}}}}
	providers := []monitor.AlertProvider{p}
	if err := Notify(&s, r, "node-a", providers); err != nil {
		t.Fatal(err)
	}
	r.Containers[0].ID = "replacement-container"
	r.Containers[0].Findings[0], r.Containers[0].Findings[1] = r.Containers[0].Findings[1], r.Containers[0].Findings[0]
	r.Images = append([]Image{{ID: "healthy-image", Status: "checked"}}, r.Images...)
	r.Inventory.Count = 2
	r.CheckedAt = r.CheckedAt.Add(time.Hour)
	if err := Notify(&s, r, "node-a", providers); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 1 {
		t.Fatal("unchanged risk repeated after deployment")
	}
	if s.Report.Containers[0].ID != "replacement-container" {
		t.Fatal("raw evidence was not retained")
	}
	r.Containers = append(r.Containers, r.Containers[0])
	if err := Notify(&s, r, "node-a", providers); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 2 {
		t.Fatal("additional affected replica hidden")
	}
	r.Images[1].Findings[0].Severity = "critical"
	if err := Notify(&s, r, "node-a", providers); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 3 {
		t.Fatal("severity escalation hidden")
	}
	r.Images[1].ID = "changed-artifact"
	if err := Notify(&s, r, "node-a", providers); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 4 {
		t.Fatal("artifact change hidden")
	}
}

func TestTrendUsesEachRecipientsLastSuccessfulNotice(t *testing.T) {
	t.Setenv("FLEETDECK_ALERT_LANGUAGE", "de")
	a, b := &provider{name: "a"}, &provider{name: "b"}
	ps := []monitor.AlertProvider{a, b}
	s := State{}
	r := Report{Release: Check{Status: "up_to_date"}, Host: Check{Status: "up_to_date"}, Inventory: Check{Status: "checked"}, Images: []Image{{Status: "checked", Findings: []Finding{{ID: "one", Severity: "critical"}}}}}
	if err := Notify(&s, r, "node", ps); err != nil {
		t.Fatal(err)
	}
	b.fail = true
	r.Images[0].Findings = append(r.Images[0].Findings, Finding{ID: "two", Severity: "critical"})
	if err := Notify(&s, r, "node", ps); err == nil {
		t.Fatal("delivery failure hidden")
	}
	b.fail = false
	r.Images[0].Findings = nil
	if err := Notify(&s, r, "node", ps); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.sent[2].Message, "kritisch 2 → 0") || !strings.Contains(b.sent[2].Message, "kritisch 1 → 0") {
		t.Fatal("wrong per-recipient comparison")
	}
}

func TestMissingEvidenceCannotSignalRecovery(t *testing.T) {
	p := &provider{name: "test"}
	s := State{}
	for _, r := range []Report{{Host: Check{Status: "update_available"}}, {}, {Release: Check{Status: "up_to_date"}, Host: Check{Status: "unrecognized"}, Inventory: Check{Status: "checked"}, Images: []Image{{}}}} {
		if err := Notify(&s, r, "node", []monitor.AlertProvider{p}); err != nil {
			t.Fatal(err)
		}
		if len(p.sent) == 0 || p.sent[len(p.sent)-1].Level == "info" || !s.Deliveries["test"].Alerted {
			t.Fatal("unverified recovery")
		}
	}
}
