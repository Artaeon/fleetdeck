package releasejob

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func qualifiedJob(t *testing.T, environment string) Request {
	t.Helper()
	r := validMaintenance(t)
	r.SchemaVersion = QualifiedMaintenanceSchemaVersion
	r.Target.Profile = "standard-core"
	r.HealthProfile = r.Target.Profile
	r.Target.Environment = environment
	q := &Qualification{ProductionTargetID: "example", StagingTargetID: "example-staging", ApprovedBy: "operator-" + strings.Repeat("a", 64), ExecutedBy: "operator-" + strings.Repeat("b", 64)}
	r.Target.ID = q.StagingTargetID
	if environment == "production" {
		receipt := "sha256:" + strings.Repeat("e", 64)
		q.StagingReceiptSHA256 = &receipt
		r.Target.ID = q.ProductionTargetID
	}
	r.Qualification = q
	r.Images = nil
	for _, component := range []string{"api", "web", "core"} {
		r.Images = append(r.Images, Image{Component: component, Reference: "registry.example.test/app/" + component + "@" + r.ManifestDigest})
	}
	return r
}

func TestQualifiedMaintenanceWireAndRoles(t *testing.T) {
	for _, env := range []string{"production", "staging"} {
		req := qualifiedJob(t, env)
		data, _ := json.Marshal(req)
		if _, err := Decode(strings.NewReader(string(data))); err != nil {
			t.Fatal(err)
		}
		if ValidateReceived(req, req.Target.ID, config.ReleaseTargetConfig{}) == nil {
			t.Fatal("CI accepted a maintenance job")
		}
		for _, bad := range []string{strings.Replace(string(data), `"approved_by":`, `"Approved_By":`, 1), strings.Replace(string(data), `"announce":false`, `"announce":true,"announce":false`, 1)} {
			if _, err := Decode(strings.NewReader(bad)); err == nil {
				t.Fatal("ambiguous request accepted")
			}
		}
		if env == "staging" {
			bad := strings.ReplaceAll(string(data), `"approved_by":`, `"staging_receipt_sha256":null,"approved_by":`)
			if _, err := Decode(strings.NewReader(bad)); err == nil {
				t.Fatal("null staging qualification accepted")
			}
		}
	}
	for name, change := range map[string]func(*Request){
		"actor collision":        func(r *Request) { r.Qualification.ExecutedBy = r.Qualification.ApprovedBy },
		"ambiguous actor":        func(r *Request) { r.Qualification.ExecutedBy = "operator" },
		"cross-target":           func(r *Request) { r.Target.ID = r.Qualification.StagingTargetID },
		"identical targets":      func(r *Request) { r.Qualification.StagingTargetID = r.Target.ID },
		"prior is candidate":     func(r *Request) { r.Target.ExpectedCurrentReleaseID = &r.ReleaseID },
		"missing stage receipt":  func(r *Request) { r.Qualification.StagingReceiptSHA256 = nil },
		"invalid stage receipt":  func(r *Request) { s := "bad"; r.Qualification.StagingReceiptSHA256 = &s },
		"stage approving itself": func(r *Request) { r.Target.Environment = "staging"; r.Target.ID = r.Qualification.StagingTargetID },
		"partial deployment":     func(r *Request) { r.Images = r.Images[:2] },
		"other service":          func(r *Request) { r.Images[2].Component = "worker" },
		"unexpected profile":     func(r *Request) { r.Target.Profile = "full" },
		"mismatched health":      func(r *Request) { r.HealthProfile = "full" },
		"legacy schema":          func(r *Request) { r.SchemaVersion = MaintenanceSchemaVersion },
		"no qualification":       func(r *Request) { r.Qualification = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := qualifiedJob(t, "production")
			change(&r)
			if r.Validate() == nil {
				t.Fatal("invalid job accepted")
			}
		})
	}
}

func TestQualifiedGuardAttestsEveryOperationAndReceipt(t *testing.T) {
	yes := true
	for _, env := range []string{"production", "staging"} {
		req := qualifiedJob(t, env)
		hash, _ := RequestSHA256(req)
		for _, op := range []string{"authorize", "freeze", "verify-drain", "verify-restored-backup", "verify-candidate", "release-writes"} {
			in := guardRequest{SchemaVersion: 2, Request: req, RequestSHA256: hash, Project: req.Target.ID, Operation: op}
			out := guardResult{SchemaVersion: 2, RequestSHA256: hash, Project: in.Project, Operation: op, Verified: true, QualificationVerified: &yes, StagingReceiptSHA256: req.Qualification.StagingReceiptSHA256}
			if op == "verify-restored-backup" || op == "verify-candidate" || op == "release-writes" {
				in.Backup = &BackupEvidence{ManifestSHA256: req.ManifestDigest}
				out.BackupManifestSHA256 = req.ManifestDigest
			}
			data, _ := json.Marshal(out)
			if err := validateGuardResponse(in, data); err != nil {
				t.Fatal(err)
			}
			for _, change := range []func(*guardResult){
				func(o *guardResult) { o.QualificationVerified = nil }, func(o *guardResult) { o.SchemaVersion = 1 }, func(o *guardResult) { o.StagingReceiptSHA256 = &req.ManifestDigest }, func(o *guardResult) { o.Operation = "other" },
			} {
				other := out
				change(&other)
				bad, _ := json.Marshal(other)
				if validateGuardResponse(in, bad) == nil {
					t.Fatal("unbound proof accepted", op)
				}
			}
		}
	}
}

func TestQualifiedBackupBindsToDrainedJob(t *testing.T) {
	req := qualifiedJob(t, "production")
	hash, _ := RequestSHA256(req)
	project := Project{Name: req.Target.ID}
	for _, bad := range []string{"", "job_id", "approval_id", "request_sha256", "target_id", "release_id", "schema_version"} {
		p := NewExternalProductionBackupProvider("/bin/sh")
		p.run = func(_ context.Context, _ string, data []byte) ([]byte, error) {
			var in map[string]any
			if err := json.Unmarshal(data, &in); err != nil {
				t.Fatal(err)
			}
			if len(in) != 10 || in["schema_version"] != float64(2) || in["request_sha256"] != hash || in["approval_id"] != req.Maintenance.ApprovalID || in["job_id"] != req.JobID || in["project"] != req.Target.ID || in["operation"] != "create-and-verify" {
				t.Fatal("unbound backup request")
			}
			out := map[string]any{"schema_version": 2, "release_id": req.ReleaseID, "target_id": req.Target.ID, "job_id": req.JobID, "approval_id": req.Maintenance.ApprovalID, "request_sha256": hash, "backup_id": "post-drain", "manifest_sha256": "sha256:" + strings.Repeat("3", 64), "verified": true, "encrypted": true, "offsite_verified": true}
			if bad == "schema_version" {
				out[bad] = 1
			} else if bad != "" {
				delete(out, bad)
			}
			return json.Marshal(out)
		}
		ev, err := p.CreateAndVerify(context.Background(), project, req)
		if bad == "" && (err != nil || !ev.Verified) || bad != "" && err == nil {
			t.Fatalf("evidence %q: %v", bad, err)
		}
		if _, err := p.Restore(context.Background(), project, req, ev); err == nil {
			t.Fatal("automatic recovery for qualified maintenance")
		}
	}
}

func TestQualifiedSuccessReplayAndHeldFailures(t *testing.T) {
	for _, env := range []string{"production", "staging"} {
		for _, failure := range []string{"", "authorize", "verify-restored-backup", "wrong-backup", "missing-health", "verify-candidate", "release-writes"} {
			e, s, r := readyHarness(t)
			j := qualifiedJob(t, env)
			s.current = j.Target.ExpectedCurrentReleaseID
			r.apply.AppliedComponents = 3
			r.health.Profile = j.HealthProfile
			r.health.ChecksPassed = 3
			r.backup.ManifestSHA256 = "sha256:" + strings.Repeat("7", 64)
			r.failStep = failure
			if failure == "missing-health" {
				r.health.ChecksPassed = 2
			}
			if failure == "wrong-backup" {
				r.backup.ManifestSHA256 = j.Maintenance.BackupManifestSHA256
			}
			e.runtime = maintenanceStub{r}
			res, err := e.Execute(context.Background(), j)
			if res.SchemaVersion != 4 || res.RequestSHA256 == "" || res.Rollback != nil || slices.Contains(r.calls, "rollback") {
				t.Fatal("unexpected maintenance result", res)
			}
			switch failure {
			case "":
				if err != nil || !res.Maintenance.WritesReleased || !res.Maintenance.FreezeVerified || !res.Maintenance.RestoreDrillVerified || !res.Backup.OffsiteVerified || res.Status != "succeeded" {
					t.Fatal(res, err)
				}
			case "authorize":
				if err == nil || len(r.calls) != 1 {
					t.Fatal("side effect before approval")
				}
			case "release-writes":
				if err == nil || res.ErrorCode != MaintenanceReleaseStateUnknown || res.Maintenance.WritesReleased {
					t.Fatal("ambiguous state reported as open")
				}
			default:
				if err == nil || res.ErrorCode != MaintenanceRecoveryRequired || slices.Contains(r.calls, "release-writes") {
					t.Fatal("recovery hold lost", res)
				}
			}
			s.reservation = Reservation{State: ReservationReplay, Result: &res}
			r.calls = nil
			replay, err := e.Execute(context.Background(), j)
			if len(r.calls) != 0 || replay.RequestSHA256 != res.RequestSHA256 || (err != nil) != (failure != "") {
				t.Fatal("replayed a side effect or changed the receipt")
			}
		}
	}
}

func TestQualifiedHostPolicySelectsOnlyTheExactEnrollment(t *testing.T) {
	runtime, base, _, dir := composeRuntimeHarness(t)
	job := qualifiedJob(t, "production")
	policy := runtime.config.Release.Targets[base.Target.ID]
	policy.Project = job.Target.ID
	policy.Environment = job.Target.Environment
	policy.Profile = job.Target.Profile
	policy.HealthProfile = job.HealthProfile
	policy.HealthURLs = []string{"https://api.example.test/health", "https://web.example.test/health", "https://core.example.test/health"}
	policy.Maintenance = &config.ReleaseMaintenanceConfig{DatabaseService: "db", GuardCommand: "/opt/guard", BackupCommand: "/opt/backup", MigratorService: "migrate-once", WriterServices: []string{"api"}, Qualification: &config.MaintenanceQualification{ProductionTargetID: job.Target.ID, StagingTargetID: job.Qualification.StagingTargetID}}
	policy.ImageRepositories = map[string]string{}
	for _, image := range job.Images {
		policy.ImageRepositories[image.Component] = strings.Split(image.Reference, "@")[0]
	}
	runtime.config.Release.Targets = map[string]config.ReleaseTargetConfig{job.Target.ID: policy}
	runtime.projects = projectStoreStub{project: Project{Name: job.Target.ID, Path: dir}}
	runtime.config.Release.AllowProduction = true
	runtime.backups = NewExternalProductionBackupProvider("/bin/false")
	if _, err := runtime.resolve(job); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RestoreBackup(context.Background(), job, BackupEvidence{}); err == nil {
		t.Fatal("runtime rollback accepted")
	}
	runtime.config.Release.AllowProduction = false
	if _, err := runtime.resolve(job); err == nil {
		t.Fatal("global production kill switch bypassed")
	}
	runtime.config.Release.AllowProduction = true
	job.Qualification.StagingTargetID = "untrusted"
	if _, err := runtime.resolve(job); err == nil {
		t.Fatal("foreign staging target accepted")
	}
	job.Qualification = nil
	job.SchemaVersion = MaintenanceSchemaVersion
	if _, err := runtime.resolve(job); err == nil {
		t.Fatal("legacy maintenance on a qualified target")
	}
}
