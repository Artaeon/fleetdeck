package db

import (
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

const registryDriver = "fleetdeck-sqlite3"

func init() {
	// Keep SQLite's WAL sidecars after the last connection closes. A later
	// read-only observer must not need directory writes to recreate them.
	// Set this on every pooled connection, not only the first writer.
	sql.Register(registryDriver, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		if c.GetFilename("main") == "" {
			return nil // In-memory databases have no WAL files to retain.
		}
		return c.SetFileControlInt("main", sqlite3.SQLITE_FCNTL_PERSIST_WAL, 1)
	}})
}

type DB struct {
	conn          *sql.DB
	readOnly      bool
	encryptionKey []byte    // optional 32-byte AES-256 key for secret encryption
	plaintextWarn sync.Once // warn once if a secret is stored without a key
}

// SetEncryptionKey configures an AES-256 key for encrypting secret values
// at rest. Pass nil to disable encryption (plaintext storage).
func (db *DB) SetEncryptionKey(key []byte) {
	db.encryptionKey = key
}

type Project struct {
	ID             string
	Name           string
	Domain         string
	GitHubRepo     string
	LinuxUser      string
	ProjectPath    string
	Template       string
	Status         string
	Source         string // "created", "imported", "discovered"
	ServerID       string // optional: links to a registered server
	BranchMappings string // JSON: {"main":"production","develop":"staging"}
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type BackupRecord struct {
	ManifestSHA256 string
	ID             string
	ProjectID      string
	Type           string // "manual", "snapshot", "scheduled"
	Trigger        string // "user", "pre-stop", "pre-restart", "pre-destroy"
	Path           string
	SizeBytes      int64
	CreatedAt      time.Time
}

type Deployment struct {
	ID         string
	ProjectID  string
	CommitSHA  string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	Log        string
}

type Secret struct {
	ID        string
	ProjectID string
	Key       string
	Value     string
}

func Open(path string) (*DB, error) {
	// DSN pragmas:
	//   _journal_mode=WAL        — concurrent readers + single writer
	//   _foreign_keys=on         — enforce FK constraints (off by default)
	//   _busy_timeout=5000       — retry lock contention for up to 5 s
	//                              before returning SQLITE_BUSY. Without
	//                              this a webhook-triggered deploy running
	//                              concurrently with a metrics refresh or
	//                              a CLI `backup create` would surface as
	//                              'database is locked' errors to the
	//                              operator. 5 s is long enough to absorb
	//                              real contention, short enough to fail
	//                              loudly on a genuinely wedged write.
	//   _txlock=immediate        — acquire write lock at BEGIN so two
	//                              writers can't both READ, both try to
	//                              upgrade, and deadlock.
	dsn := path + "?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"
	conn, err := sql.Open(registryDriver, dsn)
	if err != nil {
		return nil, err
	}

	// SQLite is a single-writer database; letting database/sql pool a
	// large number of connections just multiplies lock contention. One
	// write connection is the right answer — readers in WAL mode don't
	// block each other or the writer, so a modest read pool is fine.
	conn.SetMaxOpenConns(10)
	conn.SetMaxIdleConns(4)
	conn.SetConnMaxLifetime(time.Hour)

	if err := conn.Ping(); err != nil {
		return nil, err
	}

	db := &DB{conn: conn}

	// Run integrity check on startup
	if err := db.checkIntegrity(); err != nil {
		log.Printf("WARNING: database integrity check failed: %v", err)
		log.Printf("Attempting WAL recovery...")
		if walErr := db.walCheckpoint(); walErr != nil {
			log.Printf("WAL checkpoint failed: %v", walErr)
		} else {
			// Re-check after WAL recovery
			if err := db.checkIntegrity(); err != nil {
				log.Printf("WARNING: database still has integrity issues after WAL recovery: %v", err)
			} else {
				log.Printf("Database integrity restored after WAL recovery")
			}
		}
	}

	if err := db.migrate(); err != nil {
		return nil, err
	}

	// Create a .bak copy of the database after successful migration,
	// keeping the last 3 backups with rotation.
	if err := backupAndRotate(path, 3); err != nil {
		log.Printf("WARNING: database backup on startup failed: %v", err)
	}

	// The database (and its WAL/SHM siblings) holds deployment logs and, unless
	// encryption is configured, project secrets. SQLite creates it under the
	// process umask (typically 0644 — world-readable), so tighten it to 0600 so
	// other local users can't read it.
	restrictDBPermissions(path)

	return db, nil
}

// restrictDBPermissions best-effort restricts the SQLite database file and its
// WAL/SHM sidecars to owner-only (0600). Failures are logged but non-fatal, and
// the in-memory database has no file to protect.
func restrictDBPermissions(path string) {
	if path == "" || path == ":memory:" {
		return
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); err != nil {
			continue // sidecar may not exist yet
		}
		if err := os.Chmod(p, 0600); err != nil {
			log.Printf("WARNING: could not restrict permissions on %s: %v", p, err)
		}
	}
}

// Ping verifies the database connection is alive.
func (db *DB) Ping() error {
	return db.conn.Ping()
}

func (db *DB) Close() error {
	if db.readOnly {
		return db.conn.Close()
	}
	// Checkpoint WAL on close for a clean shutdown
	if err := db.walCheckpoint(); err != nil {
		log.Printf("WAL checkpoint on close failed: %v", err)
	}
	return db.conn.Close()
}

// checkIntegrity runs PRAGMA integrity_check and returns an error if the
// database reports any issues.
func (db *DB) checkIntegrity() error {
	var result string
	if err := db.conn.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return fmt.Errorf("integrity_check query failed: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("integrity_check returned: %s", result)
	}
	return nil
}

// walCheckpoint forces a WAL checkpoint with TRUNCATE mode, which writes
// all WAL frames back to the database file and truncates the WAL.
func (db *DB) walCheckpoint() error {
	_, err := db.conn.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// backupAndRotate creates a .bak copy of the database file and keeps
// up to maxBackups rotated copies (e.g. fleetdeck.db.bak.1, .bak.2).
func backupAndRotate(dbPath string, maxBackups int) error {
	src, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer src.Close()

	bakPath := dbPath + ".bak"

	// Rotate existing backups: .bak.2 -> .bak.3, .bak.1 -> .bak.2, .bak -> .bak.1
	// First, find existing backups
	dir := filepath.Dir(dbPath)
	base := filepath.Base(dbPath) + ".bak"
	entries, _ := os.ReadDir(dir)
	var existing []string
	for _, e := range entries {
		name := e.Name()
		if name == base || strings.HasPrefix(name, base+".") {
			existing = append(existing, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(existing)))

	// Remove oldest if at limit, then shift others up
	for _, name := range existing {
		full := filepath.Join(dir, name)
		if name == base {
			// .bak -> .bak.1
			os.Rename(full, full+".1")
		} else {
			// .bak.N -> .bak.(N+1)
			parts := strings.Split(name, ".bak.")
			if len(parts) == 2 {
				var n int
				fmt.Sscanf(parts[1], "%d", &n)
				if n >= maxBackups {
					os.Remove(full)
				} else {
					newName := filepath.Join(dir, base+fmt.Sprintf(".%d", n+1))
					os.Rename(full, newName)
				}
			}
		}
	}

	dst, err := os.Create(bakPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	_, err = io.Copy(dst, src)
	return err
}

// Snapshot creates a consistent copy of the database at the given path using
// SQLite's VACUUM INTO, which works correctly even in WAL mode.
func (db *DB) Snapshot(destPath string) error {
	// Escape single quotes in path to prevent SQL injection
	escaped := strings.ReplaceAll(destPath, "'", "''")
	_, err := db.conn.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, escaped))
	return err
}

func (db *DB) migrate() error {
	migrations := []string{
		`CREATE TABLE IF NOT EXISTS projects (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			domain TEXT NOT NULL,
			github_repo TEXT,
			linux_user TEXT NOT NULL,
			project_path TEXT NOT NULL,
			template TEXT DEFAULT 'custom',
			status TEXT DEFAULT 'created',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS deployments (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			commit_sha TEXT,
			status TEXT DEFAULT 'pending',
			started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			finished_at DATETIME,
			log TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS secrets (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			UNIQUE(project_id, key)
		)`,
		`CREATE TABLE IF NOT EXISTS backups (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			type TEXT NOT NULL DEFAULT 'manual',
			trigger_name TEXT DEFAULT 'user',
			path TEXT NOT NULL,
			size_bytes INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS servers (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			host TEXT NOT NULL,
			port TEXT DEFAULT '22',
			user TEXT DEFAULT 'root',
			key_path TEXT,
			status TEXT DEFAULT 'active',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		// app_migrations tracks application-level schema changes run via
		// 'fleetdeck migrate' or 'deploy --migrate'. Distinct from the
		// schema migrations above — those shape fleetdeck's own DB;
		// app_migrations records migrations run INSIDE the project's
		// container (e.g. 'npm run migrate', 'rails db:migrate').
		`CREATE TABLE IF NOT EXISTS app_migrations (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			command TEXT NOT NULL,
			snapshot_id TEXT,
			status TEXT NOT NULL DEFAULT 'running',
			output TEXT,
			started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			finished_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS restore_requests (
  id TEXT PRIMARY KEY, document BLOB NOT NULL, binding TEXT NOT NULL, expires INTEGER NOT NULL, consumed INTEGER
 )`,
		`CREATE INDEX IF NOT EXISTS idx_restore_requests_expires ON restore_requests(expires)`,
		`CREATE TABLE IF NOT EXISTS restore_signers (
  request_id TEXT NOT NULL REFERENCES restore_requests(id) ON DELETE CASCADE,
  fingerprint TEXT NOT NULL, principal TEXT NOT NULL,
  PRIMARY KEY(request_id,fingerprint), UNIQUE(request_id,principal)
 )`,
		`CREATE TABLE IF NOT EXISTS incident_actions (
   project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
   incident TEXT NOT NULL, kind TEXT NOT NULL, actor TEXT NOT NULL, at DATETIME NOT NULL,
   PRIMARY KEY(project_id, incident, kind, actor)
  )`,
		`CREATE TABLE IF NOT EXISTS project_runtime_evidence (project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE, evidence TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS release_jobs (
			idempotency_key TEXT PRIMARY KEY,
			job_id TEXT UNIQUE NOT NULL,
			release_id TEXT NOT NULL,
			manifest_digest TEXT NOT NULL,
			target_id TEXT NOT NULL,
			environment TEXT NOT NULL,
			request_sha256 TEXT NOT NULL,
			request_json TEXT NOT NULL,
			status TEXT NOT NULL,
			result_json TEXT,
			started_at DATETIME NOT NULL,
			finished_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS release_targets (
			target_id TEXT PRIMARY KEY,
			current_release_id TEXT NOT NULL,
			manifest_digest TEXT NOT NULL,
			updated_at DATETIME NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_release_jobs_target_started
			ON release_jobs(target_id, started_at DESC)`,
	}

	for _, m := range migrations {
		if _, err := db.conn.Exec(m); err != nil {
			return err
		}
	}

	// Column additions for existing databases (safe to re-run)
	alterStatements := []string{
		`ALTER TABLE restore_signers ADD COLUMN signature TEXT`,
		`ALTER TABLE restore_signers ADD COLUMN signed_at INTEGER`,
		`ALTER TABLE backups ADD COLUMN manifest_sha256 TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN source TEXT DEFAULT 'created'`,
		`ALTER TABLE projects ADD COLUMN server_id TEXT DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN branch_mappings TEXT DEFAULT ''`,
		`ALTER TABLE servers ADD COLUMN fleetdeck_version TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE servers ADD COLUMN fleetdeck_commit TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE servers ADD COLUMN version_checked_at DATETIME`,
	}
	for _, stmt := range alterStatements {
		if _, err := db.conn.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			return err
		}
	}

	return nil
}
