package securitywatch

import (
	"strings"
	"testing"
	"time"
)

func TestServiceCaseClearRequiresCheckedReplacement(t *testing.T) {
	state := State{}
	old := "sha256:" + strings.Repeat("a", 64)
	next := "sha256:" + strings.Repeat("b", 64)
	r := Report{CheckedAt: time.Now(), Inventory: Check{Status: "checked"}, Containers: []Container{{Project: "calendar", Service: "app", ImageID: old}}, Images: []Image{{ID: old, Status: "checked", Findings: []Finding{{ID: "CVE-fixture", Severity: "critical"}}}}}
	state.Record(r)
	first := state.Cases[0].FirstSeen
	check := func(want string) {
		t.Helper()
		r.CheckedAt = r.CheckedAt.Add(time.Hour)
		state.Record(r)
		if len(state.Cases) != 1 || state.Cases[0].Status != want || !state.Cases[0].FirstSeen.Equal(first) {
			t.Fatalf("%s: %+v", want, state.Cases)
		}
	}
	r.Images[0].Findings = nil
	check("not_observed")
	r.Images[0].ID = next
	r.Containers[0].ImageID = next
	r.Images[0].Status = "unknown"
	check("not_observed")
	r.Images[0].Status = "checked"
	r.Inventory.Status = "unknown"
	check("not_observed")
	r.Inventory.Status = "checked"
	check("replacement_scan_clear")
	if state.Cases[0].ReplacementImage != next {
		t.Fatal("missing replacement evidence")
	}
	r.Containers = append(r.Containers, Container{Project: "calendar", Service: "app", ImageID: old})
	check("not_observed")
	r.Containers = nil
	check("not_observed")
}
