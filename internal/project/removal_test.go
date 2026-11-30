package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/db"
)

func TestRemovalStopsWritersAndResumesAfterDirectoryCleanup(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	p := &db.Project{Name: "calendar", ProjectPath: t.TempDir(), Status: "running"}
	if err := database.CreateProject(p); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\ncompose) exit \"$STOP_STATUS\" ;;\nps) exit \"$INVENTORY_STATUS\" ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("STOP_STATUS", "1")
	if _, err := PrepareRemoval(database, p); err == nil {
		t.Fatal("failed stop permitted removal")
	}
	current, err := database.GetProject(p.Name)
	if err != nil || current.Status != "running" {
		t.Fatalf("lost original registration: %v", err)
	}
	t.Setenv("STOP_STATUS", "0")
	release, err := PrepareRemoval(database, p)
	if err != nil {
		t.Fatal(err)
	}
	release()
	current, err = database.GetProject(p.Name)
	if err != nil || current.Status != "deleting" {
		t.Fatalf("missing deletion checkpoint: %v", err)
	}
	if err := os.RemoveAll(p.ProjectPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INVENTORY_STATUS", "1")
	if _, err := PrepareRemoval(database, current); err == nil {
		t.Fatal("unavailable inventory permitted removal")
	}
	t.Setenv("INVENTORY_STATUS", "0")
	release, err = PrepareRemoval(database, current)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if OwnsDirectory(&db.Project{Source: "imported"}) || OwnsDirectory(&db.Project{Source: "discovered"}) {
		t.Fatal("external files marked as owned")
	}
}
