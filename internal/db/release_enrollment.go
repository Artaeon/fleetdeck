package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/releasejob"
)

// This journal is separate from executed releases. The first entry for a target
// is permanent, even after later, ordinary release completions advance it.
const enrollmentTable = `CREATE TABLE IF NOT EXISTS release_inventory_enrollments (
 target_id TEXT PRIMARY KEY NOT NULL, project_id TEXT NOT NULL, project_path TEXT NOT NULL,
 request_sha256 TEXT UNIQUE NOT NULL, request_json TEXT NOT NULL, receipt_json TEXT NOT NULL)`

var enrollmentDDL = []string{enrollmentTable,
	`CREATE TRIGGER IF NOT EXISTS release_enrollment_no_update BEFORE UPDATE ON release_inventory_enrollments BEGIN SELECT RAISE(ABORT,'immutable inventory evidence'); END`,
	`CREATE TRIGGER IF NOT EXISTS release_enrollment_no_delete BEFORE DELETE ON release_inventory_enrollments BEGIN SELECT RAISE(ABORT,'immutable inventory evidence'); END`,
	`CREATE TRIGGER IF NOT EXISTS release_enrollment_no_replace BEFORE INSERT ON release_inventory_enrollments WHEN EXISTS (SELECT 1 FROM release_inventory_enrollments WHERE target_id=NEW.target_id OR request_sha256=NEW.request_sha256) BEGIN SELECT RAISE(ABORT,'existing inventory evidence'); END`,
}

type EnrollmentRegistration struct{ ID, Path string }
type inventoryReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (d *DB) InventoryRegistration(ctx context.Context, req releasejob.Request) (EnrollmentRegistration, json.RawMessage, error) {
	return enrollmentState(ctx, d.conn, req)
}

func enrollmentState(ctx context.Context, r inventoryReader, req releasejob.Request) (reg EnrollmentRegistration, stored json.RawMessage, err error) {
	if req.Validate() != nil || req.SchemaVersion != releasejob.QualifiedMaintenanceSchemaVersion || req.Target.Environment != "production" {
		return reg, nil, errors.New("qualified production request required")
	}
	if err = r.QueryRowContext(ctx, "SELECT id,project_path FROM projects WHERE name=?", req.Target.ID).Scan(&reg.ID, &reg.Path); err != nil {
		return reg, nil, fmt.Errorf("read registered project: %w", err)
	}
	if reg.ID == "" || !filepath.IsAbs(reg.Path) || reg.Path != filepath.Clean(reg.Path) {
		return reg, nil, errors.New("invalid registered project identity")
	}
	h, err := releasejob.RequestSHA256(req)
	if err != nil {
		return reg, nil, err
	}
	var exists bool
	if err = r.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='release_inventory_enrollments')").Scan(&exists); err != nil {
		return reg, nil, err
	}
	if exists {
		var id, path, hash, raw, job string
		err = r.QueryRowContext(ctx, "SELECT project_id,project_path,request_sha256,request_json,receipt_json FROM release_inventory_enrollments WHERE target_id=?", req.Target.ID).Scan(&id, &path, &hash, &job, &raw)
		if err == nil {
			var original releasejob.Request
			var receipt releasejob.InventoryReceipt
			if id != reg.ID || path != reg.Path || hash != h || json.Unmarshal([]byte(job), &original) != nil || json.Unmarshal([]byte(raw), &receipt) != nil {
				return reg, nil, errors.New("conflicting inventory evidence")
			}
			priorHash, e := releasejob.RequestSHA256(original)
			repos := map[string]string{}
			for _, im := range req.Images {
				repos[im.Component] = strings.SplitN(im.Reference, "@", 2)[0]
			}
			if e != nil || priorHash != h || receipt.ProjectID != reg.ID || receipt.Operation != "enroll-existing" || receipt.SchemaVersion != 1 || receipt.EnrolledAt.IsZero() || !receipt.Observation.ApprovalValidAt(receipt.EnrolledAt) || receipt.JobID != req.JobID || receipt.ApprovalID != req.Maintenance.ApprovalID || receipt.Observation.Validate(req, repos) != nil {
				return reg, nil, errors.New("invalid historical inventory evidence")
			}
			return reg, json.RawMessage(raw), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return reg, nil, err
		}
	}
	if err = r.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM release_targets WHERE target_id=?)", req.Target.ID).Scan(&exists); err != nil || exists {
		if err == nil {
			err = errors.New("target already has a current release")
		}
		return reg, nil, err
	}
	if err = r.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM release_jobs WHERE job_id=? OR idempotency_key=?)", req.JobID, req.IdempotencyKey).Scan(&exists); err != nil {
		return reg, nil, err
	}
	if exists {
		return reg, nil, errors.New("inventory request already submitted as a release job")
	}
	// A historical failure after a possible mutation requires independent recovery.
	// Guard JSON before extracting fields so corrupt evidence also fails closed.
	err = r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM release_jobs WHERE target_id=? AND
  CASE WHEN status='failed' AND json_valid(result_json)
       THEN NOT (coalesce(json_extract(result_json,'$.failed_step'),'') || '/' || coalesce(json_extract(result_json,'$.error_code'),'')) IN ('expected-current-release/CURRENT_RELEASE_MISMATCH','expected-current-release/CURRENT_RELEASE_UNAVAILABLE','authorize/MAINTENANCE_APPROVAL_REJECTED','authorize/MAINTENANCE_UNAVAILABLE','preflight/PREFLIGHT_FAILED')
       ELSE 1 END)`, req.Target.ID).Scan(&exists)
	if err != nil {
		return reg, nil, err
	}
	if exists {
		return reg, nil, errors.New("target has active, completed or unresolved release history")
	}
	return reg, nil, nil
}

// RecordInventory compares the pre-observation project identity again under the
// same immediate SQLite write transaction used by normal job reservations.
func (d *DB) RecordInventory(ctx context.Context, req releasejob.Request, expected EnrollmentRegistration, observation releasejob.ExistingObservation) (json.RawMessage, error) {
	repos := map[string]string{}
	for _, im := range req.Images {
		repos[im.Component] = strings.SplitN(im.Reference, "@", 2)[0]
	}
	if err := observation.Validate(req, repos); err != nil {
		return nil, err
	}
	tx, err := d.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	reg, saved, err := enrollmentState(ctx, tx, req)
	if err != nil {
		return nil, err
	}
	if reg != expected {
		return nil, errors.New("project registration changed during observation")
	}
	if saved != nil {
		return saved, nil
	}
	for _, stmt := range enrollmentDDL {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	if !observation.ApprovalValidAt(now) {
		return nil, errors.New("inventory approval is outside its signed window")
	}
	receipt := releasejob.InventoryReceipt{SchemaVersion: 1, Operation: "enroll-existing", ProjectID: reg.ID, JobID: req.JobID, ApprovalID: req.Maintenance.ApprovalID, EnrolledAt: now, Observation: observation}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	job, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO release_inventory_enrollments (target_id,project_id,project_path,request_sha256,request_json,receipt_json) VALUES (?,?,?,?,?,?)`, req.Target.ID, reg.ID, reg.Path, observation.RequestSHA256, string(job), string(raw)); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO release_targets(target_id,current_release_id,manifest_digest,updated_at) VALUES (?,?,?,?)`, req.Target.ID, observation.PreviousReleaseID, observation.PreviousManifestDigest, now); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return raw, nil
}
