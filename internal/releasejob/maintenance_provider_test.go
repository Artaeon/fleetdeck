package releasejob

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func TestMaintenanceProviderRequiresTrustedExecutableAndBoundEvidence(t *testing.T) {
	r, req, _, _ := composeRuntimeHarness(t)
	if r.MaintenanceGuard(context.Background(), req, "authorize", nil) == nil {
		t.Fatal("ordinary target used guard")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "unsafe")
	if err := os.WriteFile(path, []byte("synthetic"), 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0777); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"relative", path, filepath.Join(dir, "missing")} {
		if _, err := validatedMaintenanceCommand(item); err == nil {
			t.Fatal("untrusted executable accepted")
		}
	}
	const trusted = "/usr/bin/true"
	if _, err := validatedMaintenanceCommand(trusted); err != nil {
		t.Skip("no system-owned test executable at expected path")
	}
	p := r.config.Release.Targets[req.Target.ID]
	p.ImageRepositories = map[string]string{}
	for _, i := range req.Images {
		p.ImageRepositories[i.Component] = strings.Split(i.Reference, "@")[0]
	}
	p.Maintenance = &config.ReleaseMaintenanceConfig{GuardCommand: trusted, BackupCommand: "/usr/bin/false", DatabaseService: "db", MigratorService: "migrate", WriterServices: []string{"api"}}
	r.config.Release.Targets[req.Target.ID] = p
	m := validMaintenance(t)
	req.SchemaVersion = 3
	req.Maintenance = m.Maintenance
	if err := r.MaintenanceGuard(context.Background(), req, "authorize", nil); err == nil || !strings.Contains(err.Error(), "response") {
		t.Fatalf("guard exit alone must not verify evidence: %v", err)
	}
}
