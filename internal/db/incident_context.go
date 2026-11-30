package db

import (
	"database/sql"
	"fmt"
	"time"
)

type IncidentRecord struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}
type IncidentAction struct {
	Kind  string    `json:"kind"`
	Actor string    `json:"actor"`
	At    time.Time `json:"at"`
}
type IncidentContext struct {
	Actions    []IncidentAction `json:"operator_actions"`
	Project    string           `json:"project"`
	At         time.Time        `json:"at"`
	Deployment *IncidentRecord  `json:"last_deployment_started"`
	Backup     *IncidentRecord  `json:"last_backup_recorded"`
}

// Correlate timestamps, without loading deployment logs or backup contents.
// The project must already have existed at detection (names can be reused).
func (db *DB) IncidentContextAt(project, incident string, at time.Time) (*IncidentContext, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := incidentProject(tx, project, at)
	if err != nil {
		return nil, err
	}
	out := &IncidentContext{Project: project, At: at}
	latest := func(query string) (*IncidentRecord, error) {
		rows, err := tx.Query(query, id, at.UTC())
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var best *IncidentRecord
		for rows.Next() {
			var entry IncidentRecord
			if err := rows.Scan(&entry.ID, &entry.At); err != nil {
				return nil, err
			}
			// SQLite's Julian date has millisecond precision. Break ties with the
			// original timestamp and exclude even a slightly later operation.
			if best != nil && entry.At.Before(best.At.Add(-time.Millisecond)) {
				break
			}
			if !entry.At.After(at) && (best == nil || entry.At.After(best.At)) {
				best = &entry
			}
		}
		return best, rows.Err()
	}
	out.Deployment, err = latest("SELECT id,started_at FROM deployments WHERE project_id=? AND julianday(started_at)<=julianday(?) ORDER BY julianday(started_at) DESC,id")
	if err != nil {
		return nil, err
	}
	out.Backup, err = latest("SELECT id,created_at FROM backups WHERE project_id=? AND julianday(created_at)<=julianday(?) ORDER BY julianday(created_at) DESC,id")
	if err != nil {
		return nil, err
	}
	// Older read-only registries can supply historical context before migration.
	var hasActions bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='incident_actions')").Scan(&hasActions); err != nil {
		return nil, err
	}
	if hasActions {
		rows, err := tx.Query("SELECT kind,actor,at FROM incident_actions WHERE project_id=? AND incident=? ORDER BY at,kind,actor", id, incident)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out.Actions = []IncidentAction{}
		for rows.Next() {
			var action IncidentAction
			if err := rows.Scan(&action.Kind, &action.Actor, &action.At); err != nil {
				return nil, err
			}
			out.Actions = append(out.Actions, action)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

func incidentProject(tx *sql.Tx, project string, at time.Time) (string, error) {
	var id string
	var created time.Time
	if err := tx.QueryRow("SELECT id,created_at FROM projects WHERE name=?", project).Scan(&id, &created); err != nil {
		return "", err
	}
	if created.After(at) {
		return "", fmt.Errorf("registered project identity is newer than this incident")
	}
	return id, nil
}

// One attestation per operator and milestone. Retrying keeps the original time.
func (db *DB) RecordIncidentAction(project, incident string, openedAt time.Time, kind, actor string) error {
	switch kind {
	case "acknowledged", "rollback_performed", "restore_performed", "traffic_switched":
	default:
		return fmt.Errorf("unknown incident milestone")
	}
	if actor == "" || len(actor) > 512 {
		return fmt.Errorf("invalid operator identity")
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := incidentProject(tx, project, openedAt)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO incident_actions(project_id,incident,kind,actor,at) VALUES(?,?,?,?,?) ON CONFLICT(project_id,incident,kind,actor) DO NOTHING", id, incident, kind, actor, time.Now().UTC())
	if err != nil {
		return err
	}
	return tx.Commit()
}
