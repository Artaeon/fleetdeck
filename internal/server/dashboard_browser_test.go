package server

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDashboardProjectBrowser(t *testing.T) {
	if os.Getenv("FLEETDECK_PLAYWRIGHT_MODULE") == "" {
		t.Skip("set FLEETDECK_PLAYWRIGHT_MODULE for Chromium")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in\n  'compose ps --all --format json') echo '{\"Name\":\"calendar-app\",\"State\":\"running\",\"Health\":\"healthy\",\"Status\":\"Up (healthy)\"}' ;;\n  *) exit 0 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	srv, _ := setupAuthTestServer(t)
	setupIncidentFixture(t, srv)
	token, err := GenerateAPIToken()
	if err != nil {
		t.Fatal(err)
	}
	srv.apiToken = token
	host := httptest.NewServer(srv.server.Handler)
	defer host.Close()
	runner := exec.CommandContext(t.Context(), "node", filepath.Join("..", "..", "tests", "integration", "dashboard-project.mjs"))
	runner.Env = append(os.Environ(), "FLEETDECK_UI_TEST_URL="+host.URL, "FLEETDECK_FIXTURE_TOKEN="+token)
	if out, err := runner.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, out)
	}
	st, err := os.Stat(filepath.Join(srv.cfg.Server.BasePath, "calendar", ".env"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("expected private environment: %v", err)
	}
}
