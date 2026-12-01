package db

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/releasejob"
)

func inventoryFixture(t *testing.T) (*DB, releasejob.Request, EnrollmentRegistration, releasejob.ExistingObservation) {
	t.Helper()
	d := openReleaseJobDB(t)
	req := releaseJobRequest()
	old := "release-old"
	off := false
	stage := "sha256:" + strings.Repeat("3", 64)
	req.SchemaVersion = 4
	req.Target = releasejob.Target{ID: "example", Environment: "production", Profile: "standard-core", ExpectedCurrentReleaseID: &old}
	req.HealthProfile = "standard-core"
	req.Backup.Required = true
	req.Migration = releasejob.MigrationPolicy{Mode: "preflight-and-apply", Compatibility: "maintenance-write-freeze"}
	req.Recovery.Mode = "operator-recovery-only"
	req.Maintenance = &releasejob.MaintenanceApproval{ApprovalID: "approval", MigrationSetSHA256: stage, RehearsalSHA256: stage, BackupID: "prior", BackupManifestSHA256: stage, Announce: &off}
	req.Qualification = &releasejob.Qualification{ProductionTargetID: "example", StagingTargetID: "example-staging", ApprovedBy: "operator-" + strings.Repeat("1", 64), ExecutedBy: "operator-" + strings.Repeat("2", 64), StagingReceiptSHA256: &stage}
	req.Images = nil
	var oldImages []releasejob.Image
	for _, service := range []string{"api", "web", "core"} {
		repo := "registry.example.test/app/" + service + "@"
		req.Images = append(req.Images, releasejob.Image{Component: service, Reference: repo + req.ManifestDigest})
		oldImages = append(oldImages, releasejob.Image{Component: service, Reference: repo + stage})
	}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	reg := EnrollmentRegistration{ID: "real-id", Path: "/srv/example"}
	if _, err := d.conn.Exec("INSERT INTO projects(id,name,domain,linux_user,project_path) VALUES (?,?,?,?,?)", reg.ID, req.Target.ID, "example.invalid", "app", reg.Path); err != nil {
		t.Fatal(err)
	}
	hash, _ := releasejob.RequestSHA256(req)
	proof := releasejob.ExistingObservation{SchemaVersion: 2, Operation: "observe-current", Project: req.Target.ID, RequestSHA256: hash, Verified: true, QualificationVerified: true, StagingReceiptSHA256: stage, AllowInventoryEnrollment: true, ApprovalValidUntil: time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), PreviousReleaseID: old, PreviousManifestDigest: stage, PreviousMigrationSetSHA256: stage, DatabaseIdentitySHA256: stage, PreviousImages: oldImages}
	return d, req, reg, proof
}

func TestInventoryRecordsOnlyPredecessorAndReplaysEvenAfterReleaseAdvances(t *testing.T) {
	ctx := context.Background()
	d, req, reg, proof := inventoryFixture(t)
	got, prior, err := d.InventoryRegistration(ctx, req)
	if err != nil || got != reg || prior != nil {
		t.Fatal(got, prior, err)
	}
	raw, err := d.RecordInventory(ctx, req, reg, proof)
	if err != nil {
		t.Fatal(err)
	}
	var result releasejob.InventoryReceipt
	if json.Unmarshal(raw, &result) != nil || result.Observation.PreviousReleaseID != *req.Target.ExpectedCurrentReleaseID || result.Observation.PreviousManifestDigest != proof.PreviousManifestDigest {
		t.Fatal("wrong predecessor journal")
	}
	current, err := d.CurrentRelease(ctx, req.Target.ID)
	if err != nil || current == nil || *current != *req.Target.ExpectedCurrentReleaseID {
		t.Fatal("candidate or absent current recorded")
	}
	var count int
	if err := d.conn.QueryRow("SELECT count(*) FROM release_jobs").Scan(&count); err != nil || count != 0 {
		t.Fatal("created a fake release")
	}
	if _, err := d.conn.Exec("UPDATE release_targets SET current_release_id=? WHERE target_id=?", req.ReleaseID, req.Target.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		_, replayed, err := d.InventoryRegistration(ctx, req)
		if err != nil || string(replayed) != string(raw) {
			t.Fatal("historical receipt changed")
		}
	}
	current, _ = d.CurrentRelease(ctx, req.Target.ID)
	if *current != req.ReleaseID {
		t.Fatal("replay rewound active release")
	}
	for _, stmt := range []string{"UPDATE release_inventory_enrollments SET project_path='other'", "DELETE FROM release_inventory_enrollments", "INSERT OR REPLACE INTO release_inventory_enrollments SELECT * FROM release_inventory_enrollments"} {
		if _, err := d.conn.Exec(stmt); err == nil {
			t.Fatal("immutable audit was changed")
		}
	}
	req.JobID = "different"
	if _, _, err := d.InventoryRegistration(ctx, req); err == nil {
		t.Fatal("different job claimed original enrollment")
	}
}

func TestEnrollmentRechecksStateInTransactionAndNeverPartiallyWrites(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"project changed", "current exists", "running", "recovery_required", "failed", "expired", "foreign digest", "unknown tags", "write failure"} {
		t.Run(state, func(t *testing.T) {
			d, req, reg, proof := inventoryFixture(t)
			switch state {
			case "project changed":
				_, _ = d.conn.Exec("UPDATE projects SET project_path='/srv/different' WHERE id=?", reg.ID)
			case "current exists":
				_, _ = d.conn.Exec("INSERT INTO release_targets VALUES(?,?,?,?)", req.Target.ID, "another", req.ManifestDigest, time.Now())
			case "running", "recovery_required", "failed":
				concurrent := req
				concurrent.JobID = "other"
				concurrent.IdempotencyKey = "other"
				h, _ := releasejob.RequestSHA256(concurrent)
				if _, err := d.Reserve(ctx, concurrent, h, time.Now()); err != nil {
					t.Fatal(err)
				}
				if _, err := d.conn.Exec("UPDATE release_jobs SET status=? WHERE job_id='other'", state); err != nil {
					t.Fatal(err)
				}
			case "expired":
				proof.ApprovalValidUntil = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			case "foreign digest":
				proof.PreviousImages[0].Reference = "registry.other.test/app/api@" + proof.DatabaseIdentitySHA256
			case "unknown tags":
				proof.PreviousImages[0].Reference = "registry.example.test/app/api:old"
			case "write failure":
				if _, err := d.conn.Exec("CREATE TRIGGER broken BEFORE INSERT ON release_targets BEGIN SELECT RAISE(ABORT,'forced atomic failure'); END"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.RecordInventory(ctx, req, reg, proof); err == nil {
				t.Fatal("unsafe adoption accepted")
			}
			var exists int
			if err := d.conn.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='release_inventory_enrollments'").Scan(&exists); err != nil || exists != 0 {
				t.Fatal("partial audit table left behind")
			}
		})
	}
}

func TestConcurrentInventoryEnrollmentProducesOneImmutableReceipt(t *testing.T) {
	d, req, reg, proof := inventoryFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]string, 8)
	errs := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			raw, err := d.RecordInventory(ctx, req, reg, proof)
			results[i], errs[i] = string(raw), err
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil || results[i] != results[0] || results[i] == "" {
			t.Fatal("concurrent enrollment did not converge", err)
		}
	}
	if _, err := OpenInventoryWriter(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("writer created nonexistent registry")
	}
}
