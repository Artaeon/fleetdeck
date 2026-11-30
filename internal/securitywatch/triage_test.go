package securitywatch

import (
	"testing"
	"time"
)

func TestTriageExceptionsRequireExactImageAndExpire(t *testing.T) {
	now := time.Now()
	f := Finding{ID: "CVE-fixture", Severity: "critical"}
	cs := []Container{{Project: "calendar", Service: "app", ImageID: "old"}, {Project: "calendar", Service: "app", ImageID: "new"}}
	imgs := []Image{{ID: "old", Status: "checked", Findings: []Finding{f}}, {ID: "new", Status: "checked", Findings: []Finding{f}}}
	meta := TriageMetadata{Services: []ServiceOwner{{Project: "calendar", Service: "app", Owner: "ops", Exposure: "public"}}, Exceptions: []FindingException{{Project: "calendar", Service: "app", Image: "old", Finding: f.ID, Expires: now.Add(time.Hour)}}}
	all, top := Prioritize(cs, imgs, meta, now)
	if len(all) != 2 || len(top) != 1 || top[0].Image != "new" || top[0].Owner != "ops" {
		t.Fatal(all, top)
	}
	_, top = Prioritize(cs, imgs, meta, now.Add(time.Hour))
	if len(top) != 2 {
		t.Fatal("expired exception suppressed a finding")
	}
}
