package server

import (
	"net/http/httptest"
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
