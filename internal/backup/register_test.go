package backup

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRegisterOffsiteBackup(t *testing.T) {
	database := newTestDB(t)
	target := createProject(t, database, "pilot")
	base := t.TempDir()
	id := uuid.NewString()
	dir := filepath.Join(base, target.Name, id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("config fixture")
	if err := os.WriteFile(filepath.Join(dir, "config"), content, 0600); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	manifest := Manifest{Version: currentManifestVersion, ProjectName: target.Name, Domain: target.Domain, CreatedAt: created.Format(time.RFC3339),
		Components: []ComponentInfo{{Type: "config", Name: "config", Path: "config", SizeBytes: int64(len(content)), Checksum: fmt.Sprintf("%x", sha256.Sum256(content))}}}
	save := func() string {
		t.Helper()
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(data))
	}
	save()
	if err := Register(database, base, target, id, ""); err == nil {
		t.Fatal("accepted missing inventory digest")
	}
	manifest.ProjectName = "other"
	if err := Register(database, base, target, id, save()); err == nil {
		t.Fatal("accepted another project's snapshot")
	}
	manifest.ProjectName = target.Name
	digest := save()
	for i := 0; i < 2; i++ {
		if err := Register(database, base, target, id, digest); err != nil {
			t.Fatal(err)
		}
	}
	records, err := database.ListBackupRecords(target.ID, 2)
	if err != nil || len(records) != 1 || (!records[0].CreatedAt.Equal(created) || records[0].ManifestSHA256 != digest) {
		t.Fatalf("incorrect imported recovery point: %+v, %v", records, err)
	}
	manifest.Trigger = "changed"
	if err := Register(database, base, target, id, save()); err == nil {
		t.Fatal("rebound an existing backup ID to a different manifest")
	}
	if _, err := VerifyExpectedBackup(dir, digest); err == nil {
		t.Fatal("an altered manifest passed the registered digest")
	}
	manifest.Trigger = ""
	save()
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Register(database, base, target, id, digest); err == nil {
		t.Fatal("accepted changed component on retry")
	}
}
