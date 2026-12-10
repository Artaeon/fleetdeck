package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRetentionProtectsRecoverableData(t *testing.T) {
	for _, tc := range []string{"corrupt", "omitted", "empty", "unknown-file", "symlink", "busy", "interrupted", "wrong-project", "success"} {
		t.Run(tc, func(t *testing.T) {
			d := newTestDB(t)
			p := createProject(t, d, "guard")
			cfg := retentionConfig(t)
			cfg.Backup.MaxManualBackups = 1
			old := createBackupRecord(t, cfg, d, p.ID, "manual", "user")
			if err := Remove(cfg, d, p.ID, old.ID); err == nil {
				t.Fatal("last copy removable")
			}
			keep := createBackupRecord(t, cfg, d, p.ID, "manual", "user")
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch tc {
			case "corrupt":
				write(filepath.Join(keep.Path, "compose.yaml"), []byte("changed"))
			case "empty", "omitted", "wrong-project":
				m, err := ReadManifest(keep.Path)
				if err != nil {
					t.Fatal(err)
				}
				switch tc {
				case "empty":
					m.Components = nil
				case "omitted":
					m.Components[0].Name = "other"
				case "wrong-project":
					m.ProjectName = "other"
				}
				v, _ := json.Marshal(m)
				write(filepath.Join(keep.Path, "manifest.json"), v)
			case "unknown-file":
				write(filepath.Join(old.Path, "untracked"), []byte("preserve"))
			case "symlink":
				moved := old.Path + "-outside"
				if os.Rename(old.Path, moved) != nil || os.Symlink(moved, old.Path) != nil {
					t.Fatal("fixture")
				}
			case "busy":
				lock, err := lockArchive(filepath.Dir(old.Path), false)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "interrupted":
				if err := os.Mkdir(filepath.Join(filepath.Dir(old.Path), ".retiring-"+old.ID), 0700); err != nil {
					t.Fatal(err)
				}
			}
			err := EnforceRetention(cfg, d, p.ID)
			_, disk := os.Stat(filepath.Join(old.Path, "compose.yaml"))
			_, catalog := d.GetBackupRecord(old.ID)
			if tc == "success" {
				if err != nil || !os.IsNotExist(disk) || catalog == nil {
					t.Fatal(err, disk, catalog)
				}
			} else if err == nil || disk != nil || catalog != nil {
				t.Fatal("lost old copy or allowed unsafe removal", err, disk, catalog)
			}
			if _, err := d.GetBackupRecord(keep.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestBackupResolutionIsUnambiguousAcrossPages(t *testing.T) {
	d := newTestDB(t)
	p := createProject(t, d, "guard")
	cfg := retentionConfig(t)
	first := createBackupRecord(t, cfg, d, p.ID, "manual", "user")
	for i := 0; i < 55; i++ {
		createBackupRecord(t, cfg, d, p.ID, "manual", "user")
	}
	if b, e := ResolveRecord(d, p.ID, first.ID); e != nil || b.ID != first.ID {
		t.Fatal("older copy unreachable")
	}
	for _, q := range []string{"", "%", "missing"} {
		if _, e := ResolveRecord(d, p.ID, q); e == nil {
			t.Fatal(q)
		}
	}
	rows, _ := d.AllBackupRecords(p.ID)
	seen := map[string]bool{}
	for _, b := range rows {
		q := b.ID[:1]
		if seen[q] {
			if _, e := ResolveRecord(d, p.ID, q); e == nil {
				t.Fatal("ambiguous prefix accepted")
			}
			return
		}
		seen[q] = true
	}
	t.Fatal("missing duplicate prefix")
}
