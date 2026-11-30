package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
)

func TestHandleDeployProjectNotFound(t *testing.T) {
	srv, _ := setupTestServer(t)

	req := httptest.NewRequest("POST", "https://fleet.example.com/api/projects/nonexistent/deploy", nil)
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleDeployProjectInvalidName(t *testing.T) {
	srv, _ := setupTestServer(t)

	req := httptest.NewRequest("POST", "https://fleet.example.com/api/projects/A/deploy", nil)
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleDeployProjectExisting(t *testing.T) {
	srv, database := setupTestServer(t)

	dir := t.TempDir()
	database.CreateProject(&db.Project{
		Name:        "deploy-api",
		Domain:      "deploy.io",
		LinuxUser:   "fleetdeck-deploy-api",
		ProjectPath: dir,
		Template:    "node",
	})

	body := `{"no_cache":true}`
	req := httptest.NewRequest("POST", "https://fleet.example.com/api/projects/deploy-api/deploy", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp map[string]string
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["status"] != "deploying" {
		t.Errorf("expected status=deploying, got %q", resp["status"])
	}
	if resp["project"] != "deploy-api" {
		t.Errorf("expected project=deploy-api, got %q", resp["project"])
	}
}

func TestEnrolledProjectRejectsLegacyDeploysAndUnsignedRestore(t *testing.T) {
	s, d := setupTestServer(t)
	p := &db.Project{Name: "protected", Domain: "calendar.example.test", LinuxUser: "fleetdeck-calendar", ProjectPath: t.TempDir()}
	if err := d.CreateProject(p); err != nil {
		t.Fatal(err)
	}
	b := &db.BackupRecord{ID: "123e4567-e89b-42d3-a456-426614174000", ProjectID: p.ID, Path: t.TempDir()}
	if err := d.CreateBackupRecord(b); err != nil {
		t.Fatal(err)
	}
	s.cfg.Release.Targets = map[string]config.ReleaseTargetConfig{"calendar": {Project: p.Name, Rehearsal: &config.RehearsalPolicy{}}}
	s.cfg.Backup.RestoreApproval = &config.RestoreApprovalPolicy{}
	for _, tc := range []struct {
		handler http.HandlerFunc
		status  int
	}{{s.handleDeployProject, 409}, {s.handleManualDeploy, 409}, {s.handleRestoreBackup, 403}} {
		req := httptest.NewRequest("POST", "/api/projects/protected", nil)
		req.SetPathValue("name", p.Name)
		req.SetPathValue("id", b.ID)
		w := httptest.NewRecorder()
		tc.handler(w, req)
		if w.Code != tc.status {
			t.Fatalf("got %d instead of %d: %s", w.Code, tc.status, w.Body.String())
		}
	}
}
