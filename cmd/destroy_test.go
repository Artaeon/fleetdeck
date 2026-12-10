package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/db"
)

func TestRetirementPreservesState(t *testing.T) {
	for _, scenario := range []string{"stop failed", "credentials", "backup", "replacement", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			d, err := db.Open(filepath.Join(dir, "catalog.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			marker := filepath.Join(dir, "preserve")
			if err = os.WriteFile(marker, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			p := &db.Project{Name: "example", ProjectPath: dir, Status: "running", GitHubRepo: "example/project"}
			if err = d.CreateProject(p); err != nil {
				t.Fatal(err)
			}
			if scenario == "credentials" {
				if err = d.SetSecret(p.ID, "sample", "fixture"); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "backup" {
				if err = d.CreateBackupRecord(&db.BackupRecord{ID: "copy", ProjectID: p.ID, Type: "manual", Path: dir}); err != nil {
					t.Fatal(err)
				}
			}
			err = retireProject(d, p, func(path string) error {
				if path != dir {
					t.Fatal("wrong project")
				}
				switch scenario {
				case "stop failed":
					return errors.New("stop refused")
				case "replacement":
					if e := d.DeleteProject(p.Name); e != nil {
						t.Fatal(e)
					}
					if e := d.CreateProject(&db.Project{Name: p.Name, ProjectPath: dir, Status: "running"}); e != nil {
						t.Fatal(e)
					}
				}
				return nil
			})
			data, e := os.ReadFile(marker)
			if e != nil || string(data) != "original" {
				t.Fatal("files changed")
			}
			got, e := d.GetProject(p.Name)
			if scenario == "empty" {
				if err != nil || e == nil {
					t.Fatal("empty registration", err, e)
				}
				return
			}
			if err == nil || e != nil {
				t.Fatal("partial retirement hidden", err, e)
			}
			if (scenario == "stop failed" || scenario == "replacement") && got.Status != "running" {
				t.Fatal("incorrect stopped state")
			}
			if scenario == "credentials" {
				if _, e = d.GetSecret(p.ID, "sample"); e != nil {
					t.Fatal("credential lost", e)
				}
			}
			if scenario == "backup" {
				if rows, e := d.AllBackupRecords(p.ID); e != nil || len(rows) != 1 {
					t.Fatal("backup lost", e)
				}
			}
		})
	}
}
