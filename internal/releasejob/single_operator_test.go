package releasejob

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func TestScopedSingleOperatorWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	req := qualifiedJob(t, "production")
	req.Qualification.ApprovalMode = SingleOperatorMode
	req.Qualification.ExecutedBy = req.Qualification.ApprovedBy
	p := config.MaintenanceQualification{ProductionTargetID: req.Target.ID, StagingTargetID: req.Qualification.StagingTargetID, SingleOperatorReleaseID: req.ReleaseID, SingleOperatorManifestDigest: req.ManifestDigest, SingleOperatorValidUntil: now.Add(2 * time.Hour).Format(time.RFC3339)}
	if req.Validate() != nil || !matchesQualification(req, &p) || !withinOperatorWindow(req, &p, now) {
		t.Fatal("exact authorization rejected")
	}
	for name, change := range map[string]func(*config.MaintenanceQualification){
		"disabled":      func(q *config.MaintenanceQualification) { q.SingleOperatorReleaseID = "" },
		"other release": func(q *config.MaintenanceQualification) { q.SingleOperatorReleaseID = "other" },
		"other manifest": func(q *config.MaintenanceQualification) {
			q.SingleOperatorManifestDigest = "sha256:" + strings.Repeat("0", 64)
		},
		"other staging":    func(q *config.MaintenanceQualification) { q.StagingTargetID = "another-stage" },
		"other production": func(q *config.MaintenanceQualification) { q.ProductionTargetID = "another" },
		"too early": func(q *config.MaintenanceQualification) {
			q.SingleOperatorValidUntil = now.Add(2*time.Hour + time.Second).Format(time.RFC3339)
		},
		"expired":    func(q *config.MaintenanceQualification) { q.SingleOperatorValidUntil = now.Format(time.RFC3339) },
		"local time": func(q *config.MaintenanceQualification) { q.SingleOperatorValidUntil = "2026-01-01T14:00:00+01:00" },
	} {
		t.Run(name, func(t *testing.T) {
			q := p
			change(&q)
			if matchesQualification(req, &q) && withinOperatorWindow(req, &q, now) {
				t.Fatal("unbound window allowed")
			}
		})
	}
	wire, _ := json.Marshal(req)
	if _, err := Decode(strings.NewReader(string(wire))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(string(wire), SingleOperatorMode, "unknown", 1), strings.Replace(string(wire), `"approval_mode":"single-operator",`, "", 1), strings.Replace(string(wire), `"approval_mode":`, `"approval_mode":"single-operator","approval_mode":`, 1), strings.Replace(string(wire), `"approved_by":"operator-a`, `"approved_by":"operator-b`, 1)} {
		if _, err := Decode(strings.NewReader(bad)); err == nil {
			t.Fatal("ambiguous or mismatched mode accepted")
		}
	}
}

func TestSingleOperatorGuardAndReceipt(t *testing.T) {
	for _, env := range []string{"staging", "production"} {
		req := qualifiedJob(t, env)
		req.Qualification.ApprovalMode = SingleOperatorMode
		req.Qualification.ExecutedBy = req.Qualification.ApprovedBy
		hash, _ := RequestSHA256(req)
		yes := true
		in := guardRequest{SchemaVersion: 2, Request: req, RequestSHA256: hash, Project: req.Target.ID, Operation: "authorize"}
		out := guardResult{SchemaVersion: 2, RequestSHA256: hash, Project: in.Project, Operation: in.Operation, Verified: true, QualificationVerified: &yes, StagingReceiptSHA256: req.Qualification.StagingReceiptSHA256}
		raw, _ := json.Marshal(out)
		if validateGuardResponse(in, raw) == nil {
			t.Fatal("unaware guard accepted")
		}
		out.ApprovalMode = SingleOperatorMode
		raw, _ = json.Marshal(out)
		if err := validateGuardResponse(in, raw); err != nil {
			t.Fatal(err)
		}
		for _, failure := range []string{"", "verify-restored-backup", "current"} {
			e, store, rt := readyHarness(t)
			store.current = req.Target.ExpectedCurrentReleaseID
			if failure == "current" {
				store.current = nil
			}
			e.runtime = maintenanceStub{rt}
			rt.health.Profile = req.HealthProfile
			rt.health.ChecksPassed = 3
			rt.apply.AppliedComponents = 3
			rt.backup.ManifestSHA256 = "sha256:" + strings.Repeat("7", 64)
			rt.failStep = failure
			result, err := e.Execute(context.Background(), req)
			if (err == nil) != (failure == "") || result.Maintenance == nil || result.Maintenance.ApprovalMode != SingleOperatorMode || result.RequestSHA256 != hash {
				t.Fatal("terminal receipt lost actual mode", failure, result, err)
			}
			store.reservation = Reservation{State: ReservationReplay, Result: &result}
			rt.calls = nil
			replay, _ := e.Execute(context.Background(), req)
			if len(rt.calls) != 0 || replay.Maintenance.ApprovalMode != SingleOperatorMode {
				t.Fatal("replay changed guard evidence")
			}
		}
	}
}

func TestLegacyGuardRejectsExplicitOperatorMode(t *testing.T) {
	in := guardRequest{SchemaVersion: 1, Project: "example-staging", RequestSHA256: "sha256:" + strings.Repeat("a", 64), Operation: "authorize"}
	out := guardResult{SchemaVersion: 1, Project: in.Project, RequestSHA256: in.RequestSHA256, Operation: in.Operation, Verified: true}
	raw, _ := json.Marshal(out)
	if err := validateGuardResponse(in, raw); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`null`, `""`, `"single-operator"`} {
		bad := strings.Replace(string(raw), "{", `{"approval_mode":`+value+",", 1)
		if validateGuardResponse(in, []byte(bad)) == nil {
			t.Fatal("legacy guard accepted an explicit approval mode", value)
		}
	}
}
