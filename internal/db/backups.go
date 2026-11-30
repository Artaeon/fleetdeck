package db

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
)

func (db *DB) CreateBackupRecord(b *BackupRecord) error {
	if b.ID == "" {
		b.ID = uuid.New().String()
	}
	b.CreatedAt = time.Now()
	if b.Type == "" {
		b.Type = "manual"
	}
	if b.Trigger == "" {
		b.Trigger = "user"
	}

	_, err := db.conn.Exec(
		`INSERT INTO backups (id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.ProjectID, b.Type, b.Trigger, b.Path, b.SizeBytes, b.CreatedAt, b.ManifestSHA256,
	)
	return err
}

func (db *DB) GetBackupRecord(id string) (*BackupRecord, error) {
	b := &BackupRecord{}
	err := db.conn.QueryRow(
		`SELECT id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256
		 FROM backups WHERE id = ?`, id,
	).Scan(&b.ID, &b.ProjectID, &b.Type, &b.Trigger, &b.Path, &b.SizeBytes, &b.CreatedAt, &b.ManifestSHA256)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("backup %q not found", id)
	}
	return b, err
}

// ResolveBackupRecord searches the project's full history. An exact ID wins
// over longer IDs. A shorter prefix must identify exactly one record.
func (db *DB) ResolveBackupRecord(projectID, prefix string) (*BackupRecord, error) {
	if prefix == "" {
		return nil, fmt.Errorf("a nonempty backup ID or prefix is required")
	}
	rows, err := db.conn.Query(
		`SELECT id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256
           FROM backups WHERE project_id = ? AND substr(id, 1, length(?)) = ?
           ORDER BY (id = ?) DESC, id LIMIT 2`, projectID, prefix, prefix, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var match *BackupRecord
	for rows.Next() {
		if match != nil {
			return nil, fmt.Errorf("backup ID prefix %q is ambiguous; use a longer ID", prefix)
		}
		b := new(BackupRecord)
		if err := rows.Scan(&b.ID, &b.ProjectID, &b.Type, &b.Trigger, &b.Path, &b.SizeBytes, &b.CreatedAt, &b.ManifestSHA256); err != nil {
			return nil, err
		}
		if b.ID == prefix {
			return b, nil
		}
		match = b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if match == nil {
		return nil, fmt.Errorf("backup %q not found for this project", prefix)
	}
	return match, nil
}

// LatestBackupTime uses the original schema so a read-only observer can run
// before the host has upgraded its registry.
func (db *DB) LatestBackupTime(projectID string) (*time.Time, error) {
	var created time.Time
	err := db.conn.QueryRow(
		`SELECT created_at FROM backups WHERE project_id = ? ORDER BY created_at DESC LIMIT 1`, projectID,
	).Scan(&created)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (db *DB) ListBackupRecords(projectID string, limit int) ([]*BackupRecord, error) {
	if limit <= 0 {
		limit = 50
	}

	rows, err := db.conn.Query(
		`SELECT id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256
		 FROM backups WHERE project_id = ? ORDER BY created_at DESC LIMIT ?`,
		projectID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var backups []*BackupRecord
	for rows.Next() {
		b := &BackupRecord{}
		if err := rows.Scan(&b.ID, &b.ProjectID, &b.Type, &b.Trigger, &b.Path, &b.SizeBytes, &b.CreatedAt, &b.ManifestSHA256); err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func (db *DB) DeleteBackupRecord(id string) error {
	_, err := db.conn.Exec(`DELETE FROM backups WHERE id = ?`, id)
	return err
}

func (db *DB) CountBackupsByType(projectID, backupType string) (int, error) {
	var count int
	err := db.conn.QueryRow(
		`SELECT COUNT(*) FROM backups WHERE project_id = ? AND type = ?`,
		projectID, backupType,
	).Scan(&count)
	return count, err
}

func (db *DB) GetOldestBackups(projectID, backupType string, limit int) ([]*BackupRecord, error) {
	rows, err := db.conn.Query(
		`SELECT id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256
		 FROM backups WHERE project_id = ? AND type = ? ORDER BY created_at ASC LIMIT ?`,
		projectID, backupType, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var backups []*BackupRecord
	for rows.Next() {
		b := &BackupRecord{}
		if err := rows.Scan(&b.ID, &b.ProjectID, &b.Type, &b.Trigger, &b.Path, &b.SizeBytes, &b.CreatedAt, &b.ManifestSHA256); err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func (db *DB) GetExpiredBackups(projectID string, beforeDate time.Time) ([]*BackupRecord, error) {
	rows, err := db.conn.Query(
		`SELECT id, project_id, type, trigger_name, path, size_bytes, created_at, manifest_sha256
		 FROM backups WHERE project_id = ? AND created_at < ?
		 ORDER BY created_at ASC`,
		projectID, beforeDate,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var backups []*BackupRecord
	for rows.Next() {
		b := &BackupRecord{}
		if err := rows.Scan(&b.ID, &b.ProjectID, &b.Type, &b.Trigger, &b.Path, &b.SizeBytes, &b.CreatedAt, &b.ManifestSHA256); err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	return backups, rows.Err()
}

func (db *DB) DeleteBackupsForProject(projectID string) error {
	_, err := db.conn.Exec(`DELETE FROM backups WHERE project_id = ?`, projectID)
	return err
}

// Preserve the original recovery point when enrolling a backup from another host.
func (db *DB) RegisterOffsiteBackup(b BackupRecord) error {
	result, err := db.conn.Exec(`INSERT INTO backups (id,project_id,type,trigger_name,path,size_bytes,created_at,manifest_sha256)
        VALUES (?,?,'imported','offsite',?,?,?,?)
        ON CONFLICT(id) DO UPDATE SET id=excluded.id
        WHERE backups.project_id=excluded.project_id AND backups.path=excluded.path
          AND backups.created_at=excluded.created_at AND backups.size_bytes=excluded.size_bytes
          AND backups.trigger_name='offsite' AND backups.manifest_sha256=excluded.manifest_sha256`, b.ID, b.ProjectID, b.Path, b.SizeBytes, b.CreatedAt, b.ManifestSHA256)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("backup ID is already registered with different metadata")
	}
	return nil
}
