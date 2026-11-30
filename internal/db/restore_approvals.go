package db

import (
	"fmt"
	"time"
)

func (d *DB) CreateRestoreRequest(id string, document []byte, binding string, expires int64) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Retain consumed approvals for operational review. Expired IDs cannot be submitted again.
	if _, err := tx.Exec("DELETE FROM restore_requests WHERE expires<?", time.Now().AddDate(0, 0, -30).Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO restore_requests(id,document,binding,expires) VALUES(?,?,?,?)", id, document, binding, expires); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) RestoreRequest(id string) ([]byte, error) {
	var doc []byte
	err := d.conn.QueryRow("SELECT document FROM restore_requests WHERE id=? AND expires>unixepoch() AND consumed IS NULL", id).Scan(&doc)
	return doc, err
}

func (d *DB) SignRestoreRequest(id, binding, fp, owner string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var eligible bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM restore_requests WHERE id=? AND binding=? AND expires>unixepoch() AND consumed IS NULL)", id, binding).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return fmt.Errorf("restore request expired, changed or already used")
	}
	if _, err := tx.Exec("INSERT INTO restore_signers(request_id,fingerprint,principal) VALUES(?,?,?) ON CONFLICT(request_id,fingerprint) DO NOTHING", id, fp, owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ConsumeRestoreRequest(id, binding string) error {
	res, err := d.conn.Exec(`UPDATE restore_requests SET consumed=unixepoch()
  WHERE id=? AND binding=? AND consumed IS NULL AND expires>unixepoch()
  AND (SELECT count(*) FROM restore_signers WHERE request_id=restore_requests.id)>=2`, id, binding)
	if err != nil {
		return err
	}
	return requireOneUpdated(res, "unused unexpired restore request with two approvals")
}
