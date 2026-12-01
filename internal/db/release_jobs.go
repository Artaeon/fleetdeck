package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/releasejob"
)

func (db *DB) Reserve(
	ctx context.Context,
	request releasejob.Request,
	requestSHA256 string,
	startedAt time.Time,
) (releasejob.Reservation, error) {
	requestJSON, err := json.Marshal(request)
	if err != nil {
		return releasejob.Reservation{}, fmt.Errorf("marshal release job request: %w", err)
	}

	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return releasejob.Reservation{}, err
	}
	defer tx.Rollback()

	var storedHash, status string
	var resultJSON sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT request_sha256, status, result_json FROM release_jobs WHERE idempotency_key = ?`,
		request.IdempotencyKey,
	).Scan(&storedHash, &status, &resultJSON)
	if err == nil {
		if storedHash != requestSHA256 {
			return releasejob.Reservation{}, errors.New("idempotency key was already used for a different release job")
		}
		if status == "running" {
			return releasejob.Reservation{}, releasejob.ErrJobInProgress
		}
		if status != "succeeded" && status != "failed" && status != "recovery_required" {
			return releasejob.Reservation{}, fmt.Errorf("stored release job has invalid status %q", status)
		}
		if !resultJSON.Valid {
			return releasejob.Reservation{}, errors.New("terminal release job has no stored result")
		}
		var result releasejob.Result
		if err := json.Unmarshal([]byte(resultJSON.String), &result); err != nil {
			return releasejob.Reservation{}, fmt.Errorf("decode stored release job result: %w", err)
		}
		if request.Qualification != nil && result.ApprovalMode() != request.Qualification.ApprovalMode {
			return releasejob.Reservation{}, errors.New("stored receipt does not match the operator mode")
		}
		return releasejob.Reservation{State: releasejob.ReservationReplay, Result: &result}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return releasejob.Reservation{}, err
	}

	// The original receipt above stays readable. A different single-operator
	// job cannot reapply an already successful release, even if an intervening
	// maintenance action subsequently changed the target's current inventory.
	if request.Qualification != nil && request.Qualification.ApprovalMode == releasejob.SingleOperatorMode {
		var deployed bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (
     SELECT 1 FROM release_jobs WHERE target_id = ? AND release_id = ? AND manifest_digest = ? AND status = 'succeeded'
   )`, request.Target.ID, request.ReleaseID, request.ManifestDigest).Scan(&deployed)
		if err != nil {
			return releasejob.Reservation{}, err
		}
		if deployed {
			return releasejob.Reservation{}, errors.New("single-operator release already completed on this target")
		}
	}

	var activeJobID string
	err = tx.QueryRowContext(ctx,
		`SELECT job_id FROM release_jobs WHERE target_id = ? AND status IN ('running','recovery_required') LIMIT 1`,
		request.Target.ID,
	).Scan(&activeJobID)
	if err == nil {
		return releasejob.Reservation{}, releasejob.ErrTargetBusy
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return releasejob.Reservation{}, err
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO release_jobs (
			idempotency_key, job_id, release_id, manifest_digest, target_id,
			environment, request_sha256, request_json, status, started_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'running', ?)`,
		request.IdempotencyKey,
		request.JobID,
		request.ReleaseID,
		request.ManifestDigest,
		request.Target.ID,
		request.Target.Environment,
		requestSHA256,
		string(requestJSON),
		startedAt,
	)
	if err != nil {
		return releasejob.Reservation{}, fmt.Errorf("insert release job reservation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return releasejob.Reservation{}, err
	}
	return releasejob.Reservation{State: releasejob.ReservationAcquired}, nil
}

func (db *DB) CurrentRelease(ctx context.Context, targetID string) (*string, error) {
	var releaseID string
	err := db.conn.QueryRowContext(ctx,
		`SELECT current_release_id FROM release_targets WHERE target_id = ?`,
		targetID,
	).Scan(&releaseID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &releaseID, nil
}

func (db *DB) CompleteSuccess(
	ctx context.Context,
	result releasejob.Result,
	manifestDigest string,
) error {
	if result.Status != "succeeded" || result.FinishedAt == nil {
		return errors.New("successful release completion requires a finished succeeded result")
	}
	if !strings.HasPrefix(manifestDigest, "sha256:") || len(manifestDigest) != 71 {
		return errors.New("successful release completion requires a sha256 manifest digest")
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return err
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	updated, err := tx.ExecContext(ctx,
		`UPDATE release_jobs SET status = 'succeeded', result_json = ?, finished_at = ?
		 WHERE idempotency_key = ? AND job_id = ? AND target_id = ? AND release_id = ? AND manifest_digest = ?
		   AND (json_extract(request_json, '$.schema_version') NOT IN (3,4) OR (json_extract(request_json, '$.schema_version') = ? AND request_sha256 = ?))
       AND COALESCE(json_extract(request_json, '$.qualification.approval_mode'), '') = ? AND status = 'running'`,
		string(resultJSON), result.FinishedAt, result.IdempotencyKey, result.JobID, result.TargetID, result.ReleaseID, manifestDigest, result.SchemaVersion, result.RequestSHA256, result.ApprovalMode(),
	)
	if err != nil {
		return err
	}
	if err := requireOneUpdated(updated, "release job success"); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO release_targets (target_id, current_release_id, manifest_digest, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(target_id) DO UPDATE SET
			current_release_id = excluded.current_release_id,
			manifest_digest = excluded.manifest_digest,
			updated_at = excluded.updated_at`,
		result.TargetID, result.ReleaseID, manifestDigest, result.FinishedAt,
	)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) CompleteFailure(ctx context.Context, result releasejob.Result) error {
	if result.Status != "failed" || result.FinishedAt == nil || result.ErrorCode == "" {
		return errors.New("failed release completion requires a finished failed result and error code")
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return err
	}
	status := "failed"
	if releasejob.IsMaintenanceVersion(result.SchemaVersion) && (result.ErrorCode == releasejob.MaintenanceRecoveryRequired || result.ErrorCode == releasejob.MaintenanceReleaseStateUnknown) {
		status = "recovery_required"
	}
	updated, err := db.conn.ExecContext(ctx,
		`UPDATE release_jobs SET status = ?, result_json = ?, finished_at = ?
		 WHERE idempotency_key = ? AND job_id = ? AND target_id = ? AND release_id = ?
		   AND (json_extract(request_json, '$.schema_version') NOT IN (3,4) OR (json_extract(request_json, '$.schema_version') = ? AND request_sha256 = ?))
       AND COALESCE(json_extract(request_json, '$.qualification.approval_mode'), '') = ? AND status = 'running'`,
		status, string(resultJSON), result.FinishedAt, result.IdempotencyKey, result.JobID, result.TargetID, result.ReleaseID, result.SchemaVersion, result.RequestSHA256, result.ApprovalMode(),
	)
	if err != nil {
		return err
	}
	return requireOneUpdated(updated, "release job failure")
}

func requireOneUpdated(result sql.Result, operation string) error {
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("%s lost its compare-and-set race", operation)
	}
	return nil
}

// MaintenanceReceipt reads only the stored terminal result. It never reserves,
// replays or transitions a job, even when the caller's approval has expired.
func (db *DB) MaintenanceReceipt(ctx context.Context, q releasejob.StatusQuery) (json.RawMessage, error) {
	var raw, jobStatus, target, release, mode string
	err := db.conn.QueryRowContext(ctx, `SELECT result_json,status,target_id,release_id,
   COALESCE(json_extract(request_json, '$.qualification.approval_mode'), '') FROM release_jobs
		WHERE job_id=? AND request_sha256=? AND json_extract(request_json, '$.schema_version')=? AND status IN ('succeeded','failed','recovery_required')`,
		q.JobID, q.RequestSHA256, q.SchemaVersion).Scan(&raw, &jobStatus, &target, &release, &mode)
	if err != nil {
		return nil, errors.New("no matching terminal maintenance receipt")
	}
	var r releasejob.Result
	if jobStatus == "recovery_required" {
		jobStatus = "failed"
	}
	if json.Unmarshal([]byte(raw), &r) != nil || !releasejob.IsMaintenanceVersion(q.SchemaVersion) ||
		r.SchemaVersion != q.SchemaVersion || r.JobID != q.JobID || r.RequestSHA256 != q.RequestSHA256 ||
		r.TargetID != target || r.ReleaseID != release || r.ApprovalMode() != mode || r.FinishedAt == nil || r.Status != jobStatus {
		return nil, errors.New("terminal maintenance receipt identity does not match")
	}
	return json.RawMessage(raw), nil
}
