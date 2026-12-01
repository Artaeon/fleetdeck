package releasejob

import (
	"context"
	"errors"
)

// Once a freeze has been attempted, even an interrupted provider call may have
// changed the target. Preserve the target lock for a separate operator recovery.
const MaintenanceRecoveryRequired = "MAINTENANCE_RECOVERY_REQUIRED"
const MaintenanceReleaseStateUnknown = "MAINTENANCE_RELEASE_STATE_UNKNOWN"

type MaintenanceEvidence struct {
	ApprovalMode         string `json:"approval_mode,omitempty"`
	ApprovalID           string `json:"approval_id"`
	FreezeVerified       bool   `json:"freeze_verified"`
	RestoreDrillVerified bool   `json:"restore_drill_verified"`
	WritesReleased       bool   `json:"writes_released"`
}

// ApprovalMode reports the operator contract recorded in a terminal receipt.
func (r Result) ApprovalMode() string {
	if r.Maintenance == nil {
		return ""
	}
	return r.Maintenance.ApprovalMode
}

type maintenanceRuntime interface {
	MaintenanceGuard(context.Context, Request, string, *BackupEvidence) error
	StopAndCheckWriters(context.Context, Request) error
}

func (e *Executor) executeMaintenance(ctx context.Context, req Request, result Result) (Result, error) {
	guard, ok := e.runtime.(maintenanceRuntime)
	if !ok {
		return e.fail(ctx, result, "authorize", "MAINTENANCE_UNAVAILABLE")
	}
	evidence := &MaintenanceEvidence{ApprovalID: req.Maintenance.ApprovalID}
	if req.Qualification != nil {
		evidence.ApprovalMode = req.Qualification.ApprovalMode
	}
	result.Maintenance = evidence
	if err := guard.MaintenanceGuard(ctx, req, "authorize", nil); err != nil {
		return e.fail(ctx, result, "authorize", "MAINTENANCE_APPROVAL_REJECTED")
	}
	pre, err := e.runtime.Preflight(ctx, req)
	result.Preflight = &pre
	if err != nil || !pre.ComposeValid || !pre.ImagesResolved || !pre.MigrationReady {
		return e.fail(ctx, result, "preflight", "PREFLIGHT_FAILED")
	}
	held := func(step string) (Result, error) {
		return e.fail(context.WithoutCancel(ctx), result, step, MaintenanceRecoveryRequired)
	}
	if err := guard.MaintenanceGuard(ctx, req, "freeze", nil); err != nil {
		return held("freeze")
	}
	if err := guard.StopAndCheckWriters(ctx, req); err != nil {
		return held("stop-writers")
	}
	if err := guard.MaintenanceGuard(ctx, req, "verify-drain", nil); err != nil {
		return held("verify-drain")
	}
	evidence.FreezeVerified = true
	backup, err := e.runtime.CreateAndVerifyBackup(ctx, req)
	result.Backup = &backup
	if err != nil || !backup.Verified || !backup.Encrypted || !backup.OffsiteVerified ||
		!identifierPattern.MatchString(backup.BackupID) || !digestPattern.MatchString(backup.ManifestSHA256) ||
		backup.BackupID == req.Maintenance.BackupID ||
		(req.SchemaVersion == QualifiedMaintenanceSchemaVersion && backup.ManifestSHA256 == req.Maintenance.BackupManifestSHA256) {
		return held("backup")
	}
	if err := guard.MaintenanceGuard(ctx, req, "verify-restored-backup", &backup); err != nil {
		return held("verify-restored-backup")
	}
	evidence.RestoreDrillVerified = true
	applied, err := e.runtime.Apply(ctx, req)
	result.Apply = &applied
	if err != nil || !applied.MigrationApplied || applied.AppliedComponents != len(req.Images) {
		return held("apply")
	}
	health, err := e.runtime.VerifyHealth(ctx, req)
	result.Health = &health
	if err != nil || health.Profile != req.HealthProfile || health.ChecksPassed < 1 ||
		(req.SchemaVersion == QualifiedMaintenanceSchemaVersion && health.ChecksPassed != len(req.Images)) {
		return held("health")
	}
	if err := guard.MaintenanceGuard(ctx, req, "verify-candidate", &backup); err != nil {
		return held("verify-candidate")
	}
	if err := guard.MaintenanceGuard(ctx, req, "release-writes", &backup); err != nil {
		return e.fail(context.WithoutCancel(ctx), result, "release-writes", MaintenanceReleaseStateUnknown)
	}
	evidence.WritesReleased = true
	return e.succeed(ctx, result, req.ManifestDigest)
}

var errMaintenancePolicy = errors.New("unauthorized maintenance target, provider or image set")
