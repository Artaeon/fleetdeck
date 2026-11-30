package releasejob

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func TestMaintenanceMigratorUsesSignedImageAndNeverStartsAsApplication(t *testing.T) {
	r, base, runner, dir := composeRuntimeHarness(t)
	req := validMaintenance(t)
	req.Target.ID = base.Target.ID
	req.Target.Profile = base.Target.Profile
	req.Images = base.Images
	p := r.config.Release.Targets[req.Target.ID]
	p.ImageRepositories = map[string]string{}
	for _, i := range req.Images {
		p.ImageRepositories[i.Component] = strings.Split(i.Reference, "@")[0]
	}
	p.Maintenance = &config.ReleaseMaintenanceConfig{GuardCommand: "/bin/guard", BackupCommand: "/bin/backup", DatabaseService: "db", MigratorService: "migrate-once", WriterServices: []string{"api"}}
	r.config.Release.Targets[req.Target.ID] = p
	runner.servicesOutput = "api\nweb\ndb"
	if _, err := r.Preflight(context.Background(), req); err == nil {
		t.Fatal("missing dedicated migrator accepted")
	}
	runner.servicesOutput += "\nmigrate-once"
	if _, err := r.Preflight(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	runner.calls = nil
	got, err := r.Apply(context.Background(), req)
	if err != nil || !got.MigrationApplied || got.AppliedComponents != len(req.Images) || len(runner.calls) != 2 {
		t.Fatal(got, err)
	}
	run, up := runner.calls[0].args, runner.calls[1].args
	if !slices.Equal(run[len(run)-7:], []string{"run", "--rm", "--no-deps", "migrate-once", "app", "migrate", "apply"}) ||
		!slices.Equal(up[len(up)-5:], []string{"up", "-d", "--no-deps", "api", "web"}) {
		t.Fatalf("incorrect launch scope: %v, %v", run, up)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".fleetdeck", "release-overrides", req.JobID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var override struct {
		Services map[string]struct{ Image string }
	}
	if json.Unmarshal(data, &override) != nil || override.Services["migrate-once"].Image != req.Images[0].Reference {
		t.Fatal("migrator image mismatch")
	}
	for _, name := range []string{"db", "web", "api", ""} {
		p.Maintenance.MigratorService = name
		if p.ValidateMaintenance() == nil {
			t.Fatal("shared/absent migrator accepted:", name)
		}
	}
}
