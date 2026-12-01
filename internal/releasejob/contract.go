// Package releasejob defines the bounded, product-neutral contract used by
// trusted control planes to ask FleetDeck to apply immutable container images.
// It intentionally contains no shell command or operator-specific routing.
package releasejob

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	SchemaVersion                     = 2
	MaintenanceSchemaVersion          = 3
	QualifiedMaintenanceSchemaVersion = 4
	MaxRequestSize                    = 256 * 1024
)

var (
	identifierPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	digestPattern     = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	imagePattern      = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)+@sha256:[a-f0-9]{64}$`)
)

// IsMaintenanceVersion identifies the two separately enrolled operator protocols.
func IsMaintenanceVersion(version int) bool {
	return version == MaintenanceSchemaVersion || version == QualifiedMaintenanceSchemaVersion
}

type Request struct {
	SchemaVersion  int                  `json:"schema_version"`
	JobID          string               `json:"job_id"`
	IdempotencyKey string               `json:"idempotency_key"`
	ReleaseID      string               `json:"release_id"`
	ManifestDigest string               `json:"manifest_digest"`
	Target         Target               `json:"target"`
	Images         []Image              `json:"images"`
	Backup         BackupPolicy         `json:"backup"`
	Migration      MigrationPolicy      `json:"migration"`
	Recovery       RecoveryPolicy       `json:"recovery"`
	HealthProfile  string               `json:"health_profile"`
	Maintenance    *MaintenanceApproval `json:"maintenance,omitempty"`
	Qualification  *Qualification       `json:"qualification,omitempty"`
}

const SingleOperatorMode = "single-operator"

type Qualification struct {
	ApprovalMode         string  `json:"approval_mode,omitempty"`
	ProductionTargetID   string  `json:"production_target_id"`
	StagingTargetID      string  `json:"staging_target_id"`
	ApprovedBy           string  `json:"approved_by"`
	ExecutedBy           string  `json:"executed_by"`
	StagingReceiptSHA256 *string `json:"staging_receipt_sha256,omitempty"`
}

var actorPattern = regexp.MustCompile(`^operator-[a-f0-9]{64}$`)

type MaintenanceApproval struct {
	ApprovalID           string `json:"approval_id"`
	MigrationSetSHA256   string `json:"migration_set_sha256"`
	RehearsalSHA256      string `json:"rehearsal_sha256"`
	BackupID             string `json:"backup_id"`
	BackupManifestSHA256 string `json:"backup_manifest_sha256"`
	Announce             *bool  `json:"announce"`
}

type Target struct {
	ID                       string  `json:"id"`
	Environment              string  `json:"environment"`
	Profile                  string  `json:"profile"`
	ExpectedCurrentReleaseID *string `json:"expected_current_release_id"`
}

type Image struct {
	Component string `json:"component"`
	Reference string `json:"reference"`
}

type BackupPolicy struct {
	Required bool `json:"required"`
}

type MigrationPolicy struct {
	Mode          string `json:"mode"`
	Compatibility string `json:"compatibility"`
}

type RecoveryPolicy struct {
	Mode string `json:"mode"`
}

func Decode(reader io.Reader) (Request, error) {
	limited := &io.LimitedReader{R: reader, N: MaxRequestSize + 1}
	var raw bytes.Buffer
	decoder := json.NewDecoder(io.TeeReader(limited, &raw))
	decoder.DisallowUnknownFields()

	var request Request
	if err := decoder.Decode(&request); err != nil {
		return Request{}, fmt.Errorf("decode release job: %w", err)
	}
	if limited.N <= 0 {
		return Request{}, fmt.Errorf("release job exceeds %d bytes", MaxRequestSize)
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Request{}, errors.New("release job contains trailing JSON")
		}
		return Request{}, fmt.Errorf("decode trailing release job data: %w", err)
	}
	if limited.N <= 0 {
		return Request{}, fmt.Errorf("release job exceeds %d bytes", MaxRequestSize)
	}
	if request.SchemaVersion == QualifiedMaintenanceSchemaVersion && !exactWireJSON(raw.Bytes(), request) {
		return Request{}, errors.New("qualified release must use exact, unique JSON members")
	}
	if err := request.Validate(); err != nil {
		return Request{}, err
	}
	return request, nil
}

func (r Request) Validate() error {
	if r.SchemaVersion != SchemaVersion && !IsMaintenanceVersion(r.SchemaVersion) {
		return fmt.Errorf("unsupported release job schema_version %d", r.SchemaVersion)
	}
	if r.SchemaVersion == QualifiedMaintenanceSchemaVersion {
		if err := r.validateQualification(); err != nil {
			return err
		}
	} else if r.Qualification != nil {
		return errors.New("qualification requires a version 4 maintenance job")
	}
	if IsMaintenanceVersion(r.SchemaVersion) {
		m := r.Maintenance
		if (r.SchemaVersion == MaintenanceSchemaVersion && r.Target.Environment != "staging") || r.Target.ExpectedCurrentReleaseID == nil ||
			r.Target.ID == "" || !r.Backup.Required || r.Migration.Mode != "preflight-and-apply" ||
			r.Migration.Compatibility != "maintenance-write-freeze" || r.Recovery.Mode != "operator-recovery-only" ||
			m == nil || !identifierPattern.MatchString(m.ApprovalID) || !identifierPattern.MatchString(m.BackupID) ||
			!digestPattern.MatchString(m.MigrationSetSHA256) || !digestPattern.MatchString(m.RehearsalSHA256) ||
			!digestPattern.MatchString(m.BackupManifestSHA256) || m.Announce == nil || *m.Announce {
			return errors.New("invalid or incomplete maintenance release")
		}
	} else if r.Maintenance != nil {
		return errors.New("maintenance approval requires the maintenance release schema")
	}
	for name, value := range map[string]string{
		"job_id":          r.JobID,
		"idempotency_key": r.IdempotencyKey,
		"release_id":      r.ReleaseID,
		"target.id":       r.Target.ID,
		"target.profile":  r.Target.Profile,
		"health_profile":  r.HealthProfile,
	} {
		if !identifierPattern.MatchString(value) {
			return fmt.Errorf("%s is not a valid bounded identifier", name)
		}
	}
	if !digestPattern.MatchString(r.ManifestDigest) {
		return errors.New("manifest_digest must be a lowercase sha256 digest")
	}
	if r.Target.Environment != "staging" && r.Target.Environment != "production" {
		return errors.New("target.environment must be staging or production")
	}
	if r.Target.ExpectedCurrentReleaseID != nil &&
		!identifierPattern.MatchString(*r.Target.ExpectedCurrentReleaseID) {
		return errors.New("target.expected_current_release_id is invalid")
	}
	if r.Target.Environment == "production" && !r.Backup.Required {
		return errors.New("production release jobs must require a backup")
	}
	if r.Migration.Mode != "preflight-and-apply" && r.Migration.Mode != "none" {
		return errors.New("migration.mode must be preflight-and-apply or none")
	}
	if r.Migration.Mode == "none" && r.Migration.Compatibility != "not-applicable" {
		return errors.New("migration.mode none requires compatibility not-applicable")
	}
	if r.Migration.Mode == "preflight-and-apply" &&
		r.Migration.Compatibility != "unreviewed" &&
		r.Migration.Compatibility != "online-expand-contract" &&
		r.Migration.Compatibility != "maintenance-write-freeze" {
		return errors.New("migration compatibility is unsupported")
	}
	if r.SchemaVersion == SchemaVersion && r.Target.Environment == "staging" && r.Recovery.Mode != "manual" {
		return errors.New("staging release jobs require manual recovery")
	}
	if r.SchemaVersion == SchemaVersion && r.Target.Environment == "production" {
		if r.Migration.Mode == "preflight-and-apply" && r.Migration.Compatibility != "online-expand-contract" {
			return errors.New("production migrations require online-expand-contract compatibility")
		}
		if r.Recovery.Mode != "runtime-only" {
			return errors.New("production release jobs require runtime-only recovery")
		}
	}
	if len(r.Images) == 0 || len(r.Images) > 32 {
		return errors.New("images must contain between 1 and 32 components")
	}

	components := make(map[string]struct{}, len(r.Images))
	for i, image := range r.Images {
		if !identifierPattern.MatchString(image.Component) {
			return fmt.Errorf("images[%d].component is invalid", i)
		}
		if _, exists := components[image.Component]; exists {
			return fmt.Errorf("images contains duplicate component %q", image.Component)
		}
		components[image.Component] = struct{}{}
		if strings.Contains(image.Reference, ":latest") || !imagePattern.MatchString(image.Reference) {
			return fmt.Errorf("images[%d].reference must be an immutable lowercase registry digest", i)
		}
	}
	return nil
}

func (r Request) validateQualification() error {
	q := r.Qualification
	if q == nil || !identifierPattern.MatchString(q.ProductionTargetID) || !identifierPattern.MatchString(q.StagingTargetID) ||
		q.ProductionTargetID == q.StagingTargetID || !actorPattern.MatchString(q.ApprovedBy) || !actorPattern.MatchString(q.ExecutedBy) {
		return errors.New("named target pair and authenticated operator identities required")
	}
	if (q.ApprovalMode != "" && q.ApprovalMode != SingleOperatorMode) ||
		(q.ApprovalMode == SingleOperatorMode) != (q.ApprovedBy == q.ExecutedBy) {
		return errors.New("operator identities do not match the approval mode")
	}
	if r.Target.Profile != "standard-core" || r.HealthProfile != r.Target.Profile || len(r.Images) != 3 ||
		r.Target.ExpectedCurrentReleaseID == nil || *r.Target.ExpectedCurrentReleaseID == r.ReleaseID {
		return errors.New("qualified maintenance requires the three-component profile and a distinct known predecessor")
	}
	for _, im := range r.Images {
		if im.Component != "api" && im.Component != "web" && im.Component != "core" {
			return errors.New("component outside the qualified profile")
		}
	}
	switch r.Target.Environment {
	case "production":
		if r.Target.ID != q.ProductionTargetID || q.StagingReceiptSHA256 == nil || !digestPattern.MatchString(*q.StagingReceiptSHA256) {
			return errors.New("production job requires its qualified staging receipt")
		}
	case "staging":
		if r.Target.ID != q.StagingTargetID || q.StagingReceiptSHA256 != nil {
			return errors.New("qualification exercise requires its isolated staging target")
		}
	default:
		return errors.New("unsupported qualification environment")
	}
	return nil
}
