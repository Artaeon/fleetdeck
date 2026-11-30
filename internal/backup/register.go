package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/project"
	"github.com/google/uuid"
)

// Register a transferred native snapshot already installed in the private backup
// store. The expected digest comes from the authenticated off-host inventory.
func Register(database *db.DB, base string, target *db.Project, id, expected string) error {
	if err := project.ValidateName(target.Name); err != nil {
		return err
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return fmt.Errorf("a full canonical backup UUID is required")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join(target.Name, id)
	if err := checkPath(root, dir, true, false); err != nil {
		return err
	}
	snap, err := root.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer snap.Close()
	info, err := snap.Stat(".")
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("transferred snapshot directory must be private")
	}
	if expected == "" {
		return fmt.Errorf("an expected manifest SHA-256 is required")
	}
	path := filepath.Join(base, dir)
	manifest, err := ReadExpectedManifest(path, expected)
	if err != nil {
		return err
	}
	if manifest.Version != currentManifestVersion || manifest.ProjectName != target.Name || manifest.Domain != target.Domain || len(manifest.Components) == 0 {
		return fmt.Errorf("a version 2 backup for the registered project and domain is required")
	}
	created, err := time.Parse(time.RFC3339, manifest.CreatedAt)
	if err != nil || created.After(time.Now()) {
		return fmt.Errorf("invalid backup creation time")
	}
	results := verifyManifest(path, manifest)
	for _, r := range results {
		if r.Status != VerifyOK {
			return fmt.Errorf("checking %s: %w", r.Component.Name, r.Error)
		}
	}
	return database.RegisterOffsiteBackup(db.BackupRecord{ID: id, ProjectID: target.ID, Path: path, SizeBytes: dirSize(path), CreatedAt: created.UTC(), ManifestSHA256: expected})
}
