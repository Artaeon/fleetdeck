package releasejob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

// ExistingObservation is a target-specific, independently authorized read of
// the predecessor. It never asserts that the candidate has been deployed.
type ExistingObservation struct {
	ApprovalMode               string  `json:"approval_mode,omitempty"`
	ApprovalValidUntil         string  `json:"approval_valid_until"`
	SchemaVersion              int     `json:"schema_version"`
	Operation                  string  `json:"operation"`
	Project                    string  `json:"project"`
	RequestSHA256              string  `json:"request_sha256"`
	Verified                   bool    `json:"verified"`
	QualificationVerified      bool    `json:"qualification_verified"`
	StagingReceiptSHA256       string  `json:"staging_receipt_sha256"`
	AllowInventoryEnrollment   bool    `json:"allow_inventory_enrollment"`
	PreviousReleaseID          string  `json:"previous_release_id"`
	PreviousManifestDigest     string  `json:"previous_manifest_digest"`
	PreviousMigrationSetSHA256 string  `json:"previous_migration_set_sha256"`
	DatabaseIdentitySHA256     string  `json:"database_identity_sha256"`
	PreviousImages             []Image `json:"previous_images"`
}

type InventoryReceipt struct {
	SchemaVersion int                 `json:"schema_version"`
	Operation     string              `json:"operation"`
	ProjectID     string              `json:"project_id"`
	JobID         string              `json:"job_id"`
	ApprovalID    string              `json:"approval_id"`
	EnrolledAt    time.Time           `json:"enrolled_at"`
	Observation   ExistingObservation `json:"observation"`
}

func EnrollmentPolicy(cfg *config.Config, req Request) (config.ReleaseTargetConfig, error) {
	if err := req.Validate(); err != nil {
		return config.ReleaseTargetConfig{}, err
	}
	if cfg == nil || !cfg.Release.Enabled || !cfg.Release.AllowProduction || req.SchemaVersion != QualifiedMaintenanceSchemaVersion || req.Target.Environment != "production" {
		return config.ReleaseTargetConfig{}, errors.New("existing release enrollment is limited to qualified production targets")
	}
	p, ok := cfg.Release.Targets[req.Target.ID]
	if !ok || p.Maintenance == nil || p.Maintenance.Qualification == nil || !p.Maintenance.Qualification.AllowInventoryEnrollment || p.ValidateMaintenance() != nil || p.Project != req.Target.ID || p.Profile != req.Target.Profile || p.HealthProfile != req.HealthProfile || p.Environment != req.Target.Environment {
		return p, errMaintenancePolicy
	}
	q := p.Maintenance.Qualification
	if !matchesQualification(req, q) {
		return p, errMaintenancePolicy
	}
	for _, i := range req.Images {
		if strings.SplitN(i.Reference, "@", 2)[0] != p.ImageRepositories[i.Component] {
			return p, errMaintenancePolicy
		}
	}
	return p, nil
}

func (r *ComposeRuntime) ObserveExisting(ctx context.Context, req Request) (ExistingObservation, error) {
	policy, err := EnrollmentPolicy(r.config, req)
	if err != nil {
		return ExistingObservation{}, err
	}
	target, err := r.resolve(req)
	if err != nil {
		return ExistingObservation{}, err
	}
	cmd, err := validatedMaintenanceCommand(policy.Maintenance.GuardCommand)
	if err != nil {
		return ExistingObservation{}, err
	}
	hash, err := RequestSHA256(req)
	if err != nil {
		return ExistingObservation{}, err
	}
	in := guardRequest{SchemaVersion: qualifiedProviderSchemaVersion, Operation: "observe-current", Project: target.project.Name, RequestSHA256: hash, Request: req}
	data, err := json.Marshal(in)
	if err != nil {
		return ExistingObservation{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	raw, err := runExternalBackupCommand(ctx, cmd, append(data, '\n'))
	if err != nil {
		return ExistingObservation{}, errors.New("independent existing release observation failed")
	}
	var proof ExistingObservation
	if err = json.Unmarshal(raw, &proof); err != nil || !exactWireJSON(raw, proof) {
		return ExistingObservation{}, errors.New("invalid enrollment evidence encoding")
	}
	if err = proof.Validate(req, policy.ImageRepositories); err != nil {
		return ExistingObservation{}, err
	}
	if !proof.ApprovalValidAt(time.Now().UTC()) {
		return ExistingObservation{}, errors.New("inventory authorization expired")
	}
	if req.Qualification.ApprovalMode == SingleOperatorMode {
		deadline, err := policy.Maintenance.Qualification.SingleOperatorDeadline()
		signedUntil, signedErr := time.Parse(time.RFC3339Nano, proof.ApprovalValidUntil)
		if err != nil || signedErr != nil || signedUntil.After(deadline) {
			return ExistingObservation{}, errors.New("inventory authorization exceeds the enrolled operator window")
		}
	}
	return proof, nil
}

func (o ExistingObservation) Validate(req Request, repositories map[string]string) error {
	if req.Validate() != nil || req.SchemaVersion != QualifiedMaintenanceSchemaVersion || req.Target.Environment != "production" {
		return errMaintenancePolicy
	}
	h, err := RequestSHA256(req)
	if err != nil || o.ApprovalMode != req.Qualification.ApprovalMode || o.SchemaVersion != qualifiedProviderSchemaVersion || o.Operation != "observe-current" || !o.Verified || !o.QualificationVerified || !o.AllowInventoryEnrollment || o.Project != req.Target.ID || o.RequestSHA256 != h || o.StagingReceiptSHA256 != *req.Qualification.StagingReceiptSHA256 ||
		o.PreviousReleaseID != *req.Target.ExpectedCurrentReleaseID || !digestPattern.MatchString(o.PreviousManifestDigest) || o.PreviousManifestDigest == req.ManifestDigest || !digestPattern.MatchString(o.PreviousMigrationSetSHA256) || !digestPattern.MatchString(o.DatabaseIdentitySHA256) || len(o.PreviousImages) != 3 || len(repositories) != 3 {
		return errors.New("unverified qualified predecessor identity")
	}
	seen := map[string]bool{}
	for _, image := range o.PreviousImages {
		repo := repositories[image.Component]
		if repo == "" || seen[image.Component] || !imagePattern.MatchString(image.Reference) || strings.SplitN(image.Reference, "@", 2)[0] != repo {
			return fmt.Errorf("invalid observed predecessor image")
		}
		seen[image.Component] = true
	}
	return nil
}

// ApprovalValidAt checks the signed host window again at the database commit.
// Historical receipts are checked against their original enrollment time.
func (o ExistingObservation) ApprovalValidAt(at time.Time) bool {
	until, err := time.Parse(time.RFC3339Nano, o.ApprovalValidUntil)
	_, offset := until.Zone()
	return err == nil && offset == 0 && until.After(at) && until.Sub(at) <= 2*time.Hour
}
