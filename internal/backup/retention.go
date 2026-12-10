package backup

import (
	"context"
	"errors"
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/backup/remote"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// ResolveRecord refuses empty and ambiguous abbreviations across the entire
// catalog, including entries outside the first page of the browser.
func ResolveRecord(d *db.DB, projectID, prefix string) (*db.BackupRecord, error) {
	if prefix == "" {
		return nil, fmt.Errorf("a backup ID is required")
	}
	rows, err := d.AllBackupRecords(projectID)
	if err != nil {
		return nil, err
	}
	var found *db.BackupRecord
	for _, b := range rows {
		if strings.HasPrefix(b.ID, prefix) {
			if found != nil {
				return nil, fmt.Errorf("ambiguous backup ID, use the complete ID")
			}
			found = b
		}
	}
	if found == nil {
		return nil, fmt.Errorf("backup not found in this project")
	}
	return found, nil
}

func lockArchive(path string, exclusive bool) (*os.File, error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if err = unix.Flock(int(dir.Fd()), mode|unix.LOCK_NB); err != nil {
		dir.Close()
		return nil, fmt.Errorf("backup directory busy or locking unavailable: %w", err)
	}
	return dir, nil
}

// These checks bind every removal to the operator's configured root, project
// and UUID. Never pass an arbitrary catalog path to recursive deletion.
func ManagedManifest(cfg *config.Config, p *db.Project, b *db.BackupRecord) (*Manifest, error) {
	id, err := uuid.Parse(b.ID)
	root := cfg.Backup.BasePath
	if err != nil || id.String() != b.ID || p.ID != b.ProjectID || !filepath.IsAbs(root) || !dockerObjectName.MatchString(p.Name) || b.Path != filepath.Join(root, p.Name, b.ID) {
		return nil, fmt.Errorf("backup is outside its managed location")
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if err = checkPath(base, p.Name+"/"+b.ID, true, false); err != nil {
		return nil, err
	}
	m, err := ReadManifest(b.Path)
	if err != nil {
		return nil, err
	}
	if m.Version != "1" || m.ProjectName != p.Name || m.Type != b.Type || len(m.Components) == 0 {
		return nil, fmt.Errorf("empty or mismatched backup manifest")
	}
	return m, nil
}

type componentKey struct{ kind, name, restore string }

func keyOf(c ComponentInfo) componentKey { return componentKey{c.Type, c.Name, c.RestorePath} }

// VerifyManaged re-reads all component bytes. This establishes local integrity
// only. A complete recovery drill still has to exercise the application.
func VerifyManaged(cfg *config.Config, p *db.Project, b *db.BackupRecord) (*Manifest, error) {
	m, err := ManagedManifest(cfg, p, b)
	if err != nil {
		return nil, err
	}
	seen := map[componentKey]bool{}
	paths := map[string]bool{}
	for _, c := range m.Components {
		if seen[keyOf(c)] || paths[c.Path] || c.Checksum == "" || c.Path == "manifest.json" {
			return nil, fmt.Errorf("duplicate component or missing checksum")
		}
		seen[keyOf(c)] = true
		paths[c.Path] = true
		if result := verifyComponent(b.Path, c); result.Status != VerifyOK {
			return nil, fmt.Errorf("integrity check failed for %s", c.Type)
		}
		if c.Type == "volume" {
			root := "."
			if c.RestorePath != "" {
				root = filepath.Base(c.RestorePath)
			}
			if err := validateBindArchive(filepath.Join(b.Path, c.Path), root); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func EnforceRetention(cfg *config.Config, d *db.DB, projectID string) error {
	return removeManaged(cfg, d, projectID, "")
}

// Remove is also used by the CLI and dashboard. Confirmation never bypasses
// the requirement for an independently re-read copy covering the same data.
func Remove(cfg *config.Config, d *db.DB, projectID, id string) error {
	if id == "" {
		return fmt.Errorf("a full backup ID is required")
	}
	return removeManaged(cfg, d, projectID, id)
}

func removeManaged(cfg *config.Config, d *db.DB, projectID, only string) error {
	p, err := d.GetProjectByID(projectID)
	if err != nil {
		return err
	}
	if !dockerObjectName.MatchString(p.Name) || !filepath.IsAbs(cfg.Backup.BasePath) {
		return fmt.Errorf("invalid managed backup location")
	}
	dir := filepath.Join(cfg.Backup.BasePath, p.Name)
	lock, err := lockArchive(dir, true)
	if err != nil {
		if os.IsNotExist(err) && only == "" {
			rows, e := d.AllBackupRecords(projectID)
			if e == nil && len(rows) == 0 {
				return nil
			}
		}
		return err
	}
	defer lock.Close()
	rows, err := d.AllBackupRecords(projectID)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	limits := map[string]int{"manual": cfg.Backup.MaxManualBackups, "snapshot": cfg.Backup.MaxSnapshots}
	cutoff := time.Now().AddDate(0, 0, -cfg.Backup.MaxAgeDays)
	keep := map[string]*db.BackupRecord{}
	verified := map[string]*Manifest{}
	for _, b := range rows {
		if b.ID == only {
			continue
		}
		if keep[b.Type] == nil {
			keep[b.Type] = b
		}
	}
	for _, b := range rows {
		counts[b.Type]++
		k := keep[b.Type]
		if only != "" {
			if b.ID != only {
				continue
			}
		} else {
			if b == k {
				continue
			}
			overCount := limits[b.Type] > 0 && counts[b.Type] > limits[b.Type]
			expired := cfg.Backup.MaxAgeDays > 0 && b.CreatedAt.Before(cutoff)
			if !overCount && !expired {
				continue
			}
		}
		if k == nil {
			return fmt.Errorf("refusing to delete the last backup of this type")
		}
		if verified[b.Type] == nil {
			verified[b.Type], err = VerifyManaged(cfg, p, k)
			if err != nil {
				return fmt.Errorf("keeping existing backups because replacement %s failed verification: %w", k.ID, err)
			}
			// Re-read the actual remote before retiring any older local copy. This
			// also covers cleanup started by later snapshots after a failed upload.
			if cfg.Backup.Remote.AutoPush {
				driver, err := remote.Open(cfg.Backup.Remote)
				if err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
				err = driver.Check(ctx, k.Path, k.ID)
				cancel()
				if err != nil {
					return fmt.Errorf("keeping older backups: %w", err)
				}
			}
		}
		old, err := ManagedManifest(cfg, p, b)
		if err != nil {
			return err
		}
		if err = retire(d, dir, b, k, old, verified[b.Type]); err != nil {
			return err
		}
		if only != "" {
			return nil
		}
	}
	if only != "" {
		return fmt.Errorf("backup not found in this project")
	}
	return nil
}

func retire(d *db.DB, dir string, b, k *db.BackupRecord, old, newer *Manifest) error {
	covered := map[componentKey]bool{}
	for _, c := range newer.Components {
		covered[keyOf(c)] = true
	}
	files := map[string]bool{"manifest.json": true}
	for _, c := range old.Components {
		if validateComponent(c) != nil || !covered[keyOf(c)] || files[c.Path] {
			return fmt.Errorf("replacement does not safely cover all original components")
		}
		files[c.Path] = true
	}
	// Do not sweep up unrelated files that someone put next to a backup.
	if err := filepath.WalkDir(b.Path, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(b.Path, path)
		if err != nil || !e.Type().IsRegular() || !files[rel] {
			return fmt.Errorf("unmanaged file in backup, keeping directory")
		}
		return nil
	}); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	staged := ".retiring-" + b.ID
	if _, err = root.Lstat(staged); !os.IsNotExist(err) {
		return fmt.Errorf("previous retirement requires inspection")
	}
	if err = root.Rename(b.ID, staged); err != nil {
		return err
	}
	if err = d.RetireBackup(b, k); err != nil {
		return errors.Join(err, root.Rename(staged, b.ID))
	}
	if err = root.RemoveAll(staged); err != nil {
		return fmt.Errorf("catalog updated, inspect %s: %w", staged, err)
	}
	return nil
}
