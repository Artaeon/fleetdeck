package server

import (
	"github.com/fleetdeck/fleetdeck/internal/audit"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func TestScopedOperationsAreBoundToProjectAndRole(t *testing.T) {
	c := config.DefaultConfig()
	for _, role := range []string{"view", "staging", "production", "restore"} {
		c.Server.OIDC.ProjectGrants = append(c.Server.OIDC.ProjectGrants, config.ProjectGrant{Project: "calendar", Role: role, Group: role + "-team"})
	}
	s := Server{cfg: c}
	for _, tc := range []struct {
		role, name, pattern string
		want                bool
	}{
		{"view", "calendar", "GET /api/projects/{name}/health", true},
		{"view", "other", "GET /api/projects/{name}/health", false},
		{"view", "calendar", "POST /api/projects/{name}/deploy", false},
		{"production", "calendar", "POST /api/projects/{name}/deploy", true},
		{"production", "calendar", "POST /api/projects/{name}/backup/{id}/restore", false},
		{"restore", "calendar", "POST /api/projects/{name}/backup/{id}/restore", true},
		{"staging", "calendar", "POST /api/projects/{name}/deploy", false},
		{"staging", "calendar", "POST /api/projects/{name}/staging-release", true},
		{"staging", "other", "POST /api/projects/{name}/staging-release", false},
		{"production", "calendar", "DELETE /api/projects/{name}", false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Pattern = tc.pattern
		r.SetPathValue("name", tc.name)
		if s.permitProject(r, []string{tc.role + "-team"}) != tc.want {
			t.Errorf("%+v", tc)
		}
	}
}

func TestRequiredAuditAcknowledgementPrecedesMutation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Audit.Enabled = true
	cfg.Audit.RequireAcknowledgement = true
	s := Server{cfg: cfg}
	r := httptest.NewRequest("POST", "/api/projects/calendar/deploy", nil)
	r.Pattern = "POST /api/projects/{name}/deploy"
	r.SetPathValue("name", "calendar")
	called := false
	handler := func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(202) }
	audit.Close()
	w := httptest.NewRecorder()
	s.auditMutation(w, r, "fixture-operator", handler)
	if called || w.Code != 503 {
		t.Fatalf("unacknowledged mutation executed: %v/%d", called, w.Code)
	}
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := audit.Init(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(audit.Close)
	w = httptest.NewRecorder()
	s.auditMutation(w, r, "fixture-operator", handler)
	raw, err := os.ReadFile(path)
	if err != nil || !called || w.Code != 202 || !strings.Contains(string(raw), "fixture-operator") || !strings.Contains(string(raw), "outcome=202") {
		t.Fatalf("missing acknowledged outcome: %v/%s", err, raw)
	}
}
