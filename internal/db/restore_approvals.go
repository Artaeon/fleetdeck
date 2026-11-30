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

func (d *DB) SignRestoreRequest(id, binding, fp, owner, signature string) error {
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
	if _, err := tx.Exec("INSERT INTO restore_signers(request_id,fingerprint,principal,signature,signed_at) VALUES(?,?,?,?,unixepoch()) ON CONFLICT(request_id,fingerprint) DO NOTHING", id, fp, owner, signature); err != nil {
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

type RestoreSigner struct {
	Principal   string  `json:"principal"`
	Fingerprint string  `json:"fingerprint"`
	SignedAt    *int64  `json:"signed_at_unix,omitempty"`
	Signature   *string `json:"signature,omitempty"`
}

type RestoreApprovalStatus struct {
	SignedDocument string          `json:"signed_document"`
	State          string          `json:"state"`
	Expires        int64           `json:"expires_unix"`
	Consumed       *int64          `json:"consumed_unix,omitempty"`
	Signers        []RestoreSigner `json:"signers"`
}

// Use one SQLite statement so the decision and its recorded signatures come
// from the same snapshot, even if a restore consumes the request concurrently.
func (d *DB) RestoreApprovalStatus(id string) (RestoreApprovalStatus, error) {
	rows, err := d.conn.Query(`SELECT r.document,r.expires,r.consumed,unixepoch(),s.principal,s.fingerprint,s.signed_at,s.signature
 FROM restore_requests r LEFT JOIN restore_signers s ON s.request_id=r.id WHERE r.id=? ORDER BY s.principal`, id)
	if err != nil {
		return RestoreApprovalStatus{}, err
	}
	defer rows.Close()
	status := RestoreApprovalStatus{Signers: []RestoreSigner{}}
	var now int64
	for rows.Next() {
		var owner, fp *string
		var signer RestoreSigner
		if err := rows.Scan(&status.SignedDocument, &status.Expires, &status.Consumed, &now, &owner, &fp, &signer.SignedAt, &signer.Signature); err != nil {
			return RestoreApprovalStatus{}, err
		}
		if owner != nil {
			signer.Principal = *owner
			signer.Fingerprint = *fp
			status.Signers = append(status.Signers, signer)
		}
	}
	if err := rows.Err(); err != nil {
		return RestoreApprovalStatus{}, err
	}
	switch {
	case status.SignedDocument == "":
		return RestoreApprovalStatus{}, fmt.Errorf("restore request not found")
	case status.Consumed != nil:
		status.State = "consumed"
	case status.Expires <= now:
		status.State = "expired"
	case len(status.Signers) >= 2:
		status.State = "quorum_recorded"
	default:
		status.State = "pending"
	}
	return status, nil
}
