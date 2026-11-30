package releasejob

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

// The two-VM workflow runs the real production transport and verifier on the
// primary. Only the synthetic calendar fixture and the public key cross hosts.
func TestHostedCalendarRehearsal(t *testing.T) {
	if os.Getenv("FLEETDECK_HOSTED_REHEARSAL") != "1" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Skip("requires the isolated two-host calendar workflow")
	}
	dir := os.Getenv("RUNNER_TEMP")
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	cfgRun, job, _, projectPath := composeRuntimeHarness(t)
	cfgRun.projects = projectStoreStub{project: Project{Name: "calendar-pilot", Path: projectPath}}
	configureProductionRequest(&job)
	previous := "calendar-1.6.0"
	job.Target.ExpectedCurrentReleaseID = &previous
	job.ReleaseID = "calendar-1.6.1"
	job.Images = []Image{{Component: "app", Reference: "alextselegidis/easyappointments@sha256:6d3a927dc16db11827018bcbc708e6ee7d4be7f577e5d0967e90a1b08b71e2e0"}}
	migration, err := os.ReadFile("../../tests/integration/standby/migration.php")
	if err != nil {
		t.Fatal(err)
	}
	target := cfgRun.config.Release.Targets[job.Target.ID]
	target.Project = "calendar-pilot"
	target.Environment = "production"
	target.MigrationService = "app"
	target.MigrationEntrypoint = "/usr/local/bin/php"
	target.MigrationArgs = []string{"-r", strings.TrimSpace(string(migration))}
	target.Rehearsal = &config.RehearsalPolicy{Command: "/etc/fleetdeck-drill/fleetdeck-drill-transport", WorkerKey: read("exchange/worker.pub")}
	cfgRun.config.Release.Targets[job.Target.ID] = target
	cfgRun.config.Release.AllowProduction = true
	cfgRun.backups = &productionBackupStub{}
	proof, err := cfgRun.Rehearse(context.Background(), job, BackupEvidence{BackupID: read("backup-id"), ManifestSHA256: "sha256:" + read("manifest-digest"), Verified: true, Encrypted: true, OffsiteVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "rehearsal-result.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}
