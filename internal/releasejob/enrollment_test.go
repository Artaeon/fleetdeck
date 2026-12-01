package releasejob

import (
	"strings"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

func TestExistingEnrollmentIsSeparateFromApplyingRelease(t *testing.T) {
	r := qualifiedJob(t, "production")
	p := config.ReleaseTargetConfig{Project: r.Target.ID, Profile: r.Target.Profile, Environment: r.Target.Environment, HealthProfile: r.HealthProfile, HealthURLs: []string{"https://api.example.test/", "https://web.example.test/", "https://core.example.test/"}, MigrationService: "api", MigrationArgs: []string{"apply"}, ImageRepositories: map[string]string{}, Maintenance: &config.ReleaseMaintenanceConfig{GuardCommand: "/root/guard", BackupCommand: "/root/backup", DatabaseService: "db", MigratorService: "migrate-once", WriterServices: []string{"api"}, Qualification: &config.MaintenanceQualification{ProductionTargetID: r.Qualification.ProductionTargetID, StagingTargetID: r.Qualification.StagingTargetID}}}
	for _, i := range r.Images {
		p.ImageRepositories[i.Component] = strings.Split(i.Reference, "@")[0]
	}
	cfg := config.DefaultConfig()
	cfg.Release.Enabled = true
	cfg.Release.AllowProduction = true
	cfg.Release.Targets = map[string]config.ReleaseTargetConfig{r.Target.ID: p}
	if _, err := EnrollmentPolicy(cfg, r); err == nil {
		t.Fatal("ordinary qualified target enabled inventory adoption")
	}
	p.Maintenance.Qualification.AllowInventoryEnrollment = true
	if _, err := EnrollmentPolicy(cfg, r); err != nil {
		t.Fatal(err)
	}
	if _, err := EnrollmentPolicy(cfg, qualifiedJob(t, "staging")); err == nil {
		t.Fatal("stage enrollment accepted")
	}
	cfg.Release.AllowProduction = false
	if _, err := EnrollmentPolicy(cfg, r); err == nil {
		t.Fatal("production kill switch ignored")
	}
	cfg.Release.AllowProduction = true
	q := r.Qualification.StagingTargetID
	r.Qualification.StagingTargetID = "another-stage"
	if _, err := EnrollmentPolicy(cfg, r); err == nil {
		t.Fatal("wrong counterpart accepted")
	}
	r.Qualification.StagingTargetID = q
	if ValidateReceived(r, r.Target.ID, p) == nil {
		t.Fatal("restricted CI receiver can enroll a project")
	}
	previous := "sha256:" + strings.Repeat("9", 64)
	h, _ := RequestSHA256(r)
	evidence := ExistingObservation{SchemaVersion: 2, Operation: "observe-current", Project: r.Target.ID, RequestSHA256: h, Verified: true, QualificationVerified: true, AllowInventoryEnrollment: true, ApprovalValidUntil: time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), StagingReceiptSHA256: *r.Qualification.StagingReceiptSHA256, PreviousReleaseID: *r.Target.ExpectedCurrentReleaseID, PreviousManifestDigest: previous, PreviousMigrationSetSHA256: previous, DatabaseIdentitySHA256: previous, PreviousImages: append([]Image(nil), r.Images...)}
	if err := evidence.Validate(r, p.ImageRepositories); err != nil {
		t.Fatal(err)
	}
	// An ordinary observation cannot satisfy an explicitly single-operator
	// request, even with its request digest and all other evidence populated.
	one := r
	single := *r.Qualification
	single.ApprovalMode = SingleOperatorMode
	single.ExecutedBy = single.ApprovedBy
	one.Qualification = &single
	if _, err := EnrollmentPolicy(cfg, one); err == nil {
		t.Fatal("missing single-operator enrollment accepted")
	}
	enrollment := p.Maintenance.Qualification
	enrollment.SingleOperatorReleaseID = r.ReleaseID
	enrollment.SingleOperatorManifestDigest = r.ManifestDigest
	enrollment.SingleOperatorValidUntil = evidence.ApprovalValidUntil
	if _, err := EnrollmentPolicy(cfg, one); err != nil {
		t.Fatal(err)
	}
	singleEvidence := evidence
	singleEvidence.RequestSHA256, _ = RequestSHA256(one)
	if singleEvidence.Validate(one, p.ImageRepositories) == nil {
		t.Fatal("legacy guard allowed single-operator inventory")
	}
	singleEvidence.ApprovalMode = SingleOperatorMode
	if err := singleEvidence.Validate(one, p.ImageRepositories); err != nil {
		t.Fatal(err)
	}
	for label, edit := range map[string]func(*ExistingObservation){
		"wrong phase":           func(o *ExistingObservation) { o.Operation = "authorize" },
		"wrong ABI":             func(o *ExistingObservation) { o.SchemaVersion = 1 },
		"wrong digest":          func(o *ExistingObservation) { o.RequestSHA256 = previous },
		"missing authorization": func(o *ExistingObservation) { o.AllowInventoryEnrollment = false },
		"wrong qualification":   func(o *ExistingObservation) { o.StagingReceiptSHA256 = previous },
		"wrong manifest":        func(o *ExistingObservation) { o.PreviousManifestDigest = r.ManifestDigest },
		"candidate as current":  func(o *ExistingObservation) { o.PreviousReleaseID = r.ReleaseID },
		"missing DB":            func(o *ExistingObservation) { o.DatabaseIdentitySHA256 = "" },
		"missing migrations":    func(o *ExistingObservation) { o.PreviousMigrationSetSHA256 = "" },
		"components missing":    func(o *ExistingObservation) { o.PreviousImages = o.PreviousImages[:2] },
		"duplicate components":  func(o *ExistingObservation) { o.PreviousImages[1] = o.PreviousImages[0] },
		"wrong audience":        func(o *ExistingObservation) { o.Project = "another" },
	} {
		t.Run(label, func(t *testing.T) {
			copy := evidence
			copy.PreviousImages = append([]Image(nil), evidence.PreviousImages...)
			edit(&copy)
			if copy.Validate(r, p.ImageRepositories) == nil {
				t.Fatal("incorrect host evidence accepted")
			}
		})
	}
	for _, s := range []string{"", time.Now().UTC().Add(-1 * time.Second).Format(time.RFC3339Nano), time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339Nano), "forever"} {
		evidence.ApprovalValidUntil = s
		if evidence.ApprovalValidAt(time.Now()) {
			t.Fatal("unbounded approval accepted")
		}
	}
}
