package securitywatch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCountDistinctAdvisoriesSeparateRuntimeAndPrivateDetails(t *testing.T) {
	f := Finding{"PRIVATE-identifier", "critical"}
	r := Report{Release: Check{Status: "unknown"}, Host: Check{Status: "update_available", Count: 4, RebootRequired: true}, Images: []Image{{ID: "PRIVATE-1", Status: "checked", Findings: []Finding{f, {"second", "high"}}}, {ID: "PRIVATE-2", Status: "checked", Findings: []Finding{f}}, {ID: "PRIVATE-3", Status: "unknown"}}, Containers: []Container{{ID: "PRIVATE", Findings: []Finding{{"setting", "critical"}}}}}
	title, msg := operatorSummary(r, "de")
	if !strings.Contains(title, "Kritische") || strings.Contains(msg, "PRIVATE") {
		t.Fatal(title, msg)
	}
	for _, term := range []string{"1 kritisch, 1 hoch", "Betroffene Images · 2", "2 von 3", "Kritische Einstellungen · 1", "Systempaket-Updates · 4", "Neustart", "Image-Prüfungen · 1", "Versionsvergleich offen"} {
		if !strings.Contains(msg, term) {
			t.Fatal(term, msg)
		}
	}
	if title, _ := operatorSummary(Report{}, "en"); !strings.Contains(title, "cleared") {
		t.Fatal(title)
	}
}
func TestExplicitCandidateChannel(t *testing.T) {
	const releases = `[{"tag_name":"v1.0.0-rc.2","prerelease":true},{"tag_name":"v1.0.0-rc.10","prerelease":true},{"tag_name":"v2.0.0-rc.1","prerelease":true,"draft":true},{"tag_name":"v2.0.0-beta.1","prerelease":true}]`
	for _, x := range []struct {
		installed, body, status string
		code                    int
	}{{"1.0.0-rc.2", releases, "update_available", 200}, {"1.0.0-rc.10", releases, "up_to_date", 200}, {"1.0.0-rc.11", releases, "unknown", 200}, {"1.0.0-rc.10", `[{"tag_name":"v1.0.0","prerelease":false}]`, "update_available", 200}, {"1.0.0-rc.10", "[", "unknown", 200}, {"1.0.0-rc.10", "{}", "unknown", 403}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/repos/a/b/releases" || r.URL.Query().Get("page") != "1" {
				t.Error("wrong route")
			}
			w.WriteHeader(x.code)
			fmt.Fprint(w, x.body)
		}))
		c := New()
		c.API = s.URL
		c.IncludeCandidates = true
		v := c.release(context.Background(), "a/b", x.installed)
		s.Close()
		if v.Status != x.status {
			t.Fatal(v, x)
		}
	}
}
