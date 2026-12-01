package releasejob

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func validMaintenance(t *testing.T) Request {
	t.Helper()
	r := validRequest(t)
	base := "previous-release"
	announce := false
	r.SchemaVersion = MaintenanceSchemaVersion
	r.Target.ExpectedCurrentReleaseID = &base
	r.Migration.Compatibility = "maintenance-write-freeze"
	r.Recovery.Mode = "operator-recovery-only"
	r.Backup.Required = true
	r.Maintenance = &MaintenanceApproval{ApprovalID: "approval", MigrationSetSHA256: r.ManifestDigest, RehearsalSHA256: r.ManifestDigest, BackupID: "prior", BackupManifestSHA256: r.ManifestDigest, Announce: &announce}
	return r
}

func TestMaintenanceRequestFailsClosed(t *testing.T) {
	// Shared sorted-key digest computed independently of Go's struct encoding.
	hash, err := RequestSHA256(validMaintenance(t))
	if err != nil || hash != "sha256:4d31d8dc4c15d7f3bedaed9904a81c79cceac4735848bf9e2c5f88c14c25fa63" {
		t.Fatal("canonical receipt hash changed", hash, err)
	}
	if err := validMaintenance(t).Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Request){
		"production":          func(r *Request) { r.Target.Environment = "production" },
		"v2":                  func(r *Request) { r.SchemaVersion = 2 },
		"missing predecessor": func(r *Request) { r.Target.ExpectedCurrentReleaseID = nil },
		"missing approval":    func(r *Request) { r.Maintenance = nil },
		"no backup":           func(r *Request) { r.Backup.Required = false },
		"bad proof":           func(r *Request) { r.Maintenance.RehearsalSHA256 = "unproven" },
		"no explicit no mail": func(r *Request) { r.Maintenance.Announce = nil },
		"mail":                func(r *Request) { *r.Maintenance.Announce = true },
		"automatic rollback":  func(r *Request) { r.Recovery.Mode = "runtime-only" },
	} {
		t.Run(name, func(t *testing.T) {
			r := validMaintenance(t)
			change(&r)
			if r.Validate() == nil {
				t.Fatal("unsafe request accepted")
			}
		})
	}
	r := validMaintenance(t)
	if ValidateReceived(r, r.Target.ID, config.ReleaseTargetConfig{}) == nil {
		t.Fatal("CI accepted maintenance")
	}
}

type maintenanceStub struct{ *fakeRuntime }

func (m maintenanceStub) MaintenanceGuard(_ context.Context, r Request, op string, b *BackupEvidence) error {
	if (op == "verify-restored-backup" || op == "verify-candidate" || op == "release-writes") != (b != nil) {
		return errors.New("backup binding missing")
	}
	if b != nil && b.BackupID != m.backup.BackupID {
		return errors.New("wrong backup")
	}
	return m.step(op)
}
func (m maintenanceStub) StopAndCheckWriters(context.Context, Request) error {
	return m.step("stop-writers")
}

func TestAllMaintenancePhasesAndFailureBoundaries(t *testing.T) {
	steps := []string{"authorize", "preflight", "freeze", "stop-writers", "verify-drain", "backup", "verify-restored-backup", "apply", "health", "verify-candidate", "release-writes"}
	for _, failed := range append(slices.Clone(steps), "success") {
		t.Run(failed, func(t *testing.T) {
			e, s, r := readyHarness(t)
			j := validMaintenance(t)
			s.current = j.Target.ExpectedCurrentReleaseID
			r.failStep = failed
			e.runtime = maintenanceStub{r}
			res, err := e.Execute(context.Background(), j)
			if res.RequestSHA256 == "" || res.SchemaVersion != 3 {
				t.Fatal("receipt missing identity")
			}
			if failed == "success" {
				if err != nil || !slices.Equal(r.calls, steps) || !res.Maintenance.FreezeVerified || !res.Maintenance.RestoreDrillVerified || !res.Maintenance.WritesReleased || res.Rollback != nil {
					t.Fatalf("invalid successful rehearsal: %+v %v", res, err)
				}
				return
			}
			i := slices.Index(steps, failed)
			if err == nil || s.failed == nil || s.succeeded != nil || !slices.Equal(r.calls, steps[:i+1]) || res.Rollback != nil {
				t.Fatalf("unexpected %s sequence %v", failed, r.calls)
			}
			if i >= 2 && failed != "release-writes" && res.ErrorCode != MaintenanceRecoveryRequired {
				t.Fatal("lost recovery hold")
			}
			if failed == "release-writes" && res.ErrorCode != MaintenanceReleaseStateUnknown {
				t.Fatal("unknown write state was reported as known")
			}
		})
	}
}

func TestMaintenanceRejectsReusedBackupAndDoesNotRerunFailure(t *testing.T) {
	e, s, r := readyHarness(t)
	j := validMaintenance(t)
	s.current = j.Target.ExpectedCurrentReleaseID
	r.backup.BackupID = j.Maintenance.BackupID
	e.runtime = maintenanceStub{r}
	failed, err := e.Execute(context.Background(), j)
	if err == nil || failed.FailedStep != "backup" || slices.Contains(r.calls, "apply") {
		t.Fatal("used the previous backup")
	}
	s.reservation = Reservation{State: ReservationReplay, Result: &failed}
	r.calls = nil
	if _, err := e.Execute(context.Background(), j); err == nil || len(r.calls) != 0 {
		t.Fatal("failed replay re-executed or succeeded")
	}
}

func TestGuardEvidenceIsBoundToExactInvocation(t *testing.T) {
	j := validMaintenance(t)
	hash, _ := RequestSHA256(j)
	in := guardRequest{1, "verify-restored-backup", "sample", hash, j, &BackupEvidence{ManifestSHA256: j.ManifestDigest}}
	result := guardResult{SchemaVersion: 1, Operation: in.Operation, Project: in.Project, RequestSHA256: hash, BackupManifestSHA256: j.ManifestDigest, Verified: true}
	data, _ := json.Marshal(result)
	if validateGuardResponse(in, data) != nil {
		t.Fatal("valid evidence rejected")
	}
	for _, bad := range []string{string(data) + " {}", strings.Replace(string(data), "sample", "other", 1), strings.Replace(string(data), "verify-restored-backup", "authorize", 1), strings.Replace(string(data), hash, j.ManifestDigest, 1), strings.Replace(string(data), j.ManifestDigest, "", 1), strings.Replace(string(data), "true", "false", 1)} {
		if validateGuardResponse(in, []byte(bad)) == nil {
			t.Fatal("invalid evidence accepted")
		}
	}
}

func TestReadOnlySelectorRejectsUnknownAndOversize(t *testing.T) {
	h := "sha256:" + strings.Repeat("a", 64)
	q := "{\"schema_version\":3,\"job_id\":\"sample\",\"request_sha256\":\"" + h + "\"}"
	if _, err := DecodeStatus(strings.NewReader(q)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{q + " {}", q + strings.Repeat(" ", 4096), strings.Replace(q, "\"job_id\"", "\"job\"", 1), strings.Replace(q, h, "1", 1)} {
		if _, err := DecodeStatus(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}
}
