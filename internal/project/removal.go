package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/deploy"
)

// OwnsDirectory identifies projects whose files FleetDeck created.
func OwnsDirectory(p *db.Project) bool {
	return p.Source == "created" || p.Source == "dashboard"
}

// Stop writers and preserve a durable checkpoint for retries. Keep the lock
// until the caller finishes its account, file and registry operations.
func PrepareRemoval(database *db.DB, p *db.Project) (func(), error) {
	release := func() {}
	_, statErr := os.Lstat(p.ProjectPath)
	if statErr == nil {
		lock, err := deploy.AcquireLock(p.ProjectPath)
		if err != nil {
			return nil, err
		}
		release = func() { _ = lock.Release() }
	} else if !errors.Is(statErr, os.ErrNotExist) || p.Status != "deleting" {
		return nil, fmt.Errorf("cannot access registered project directory: %w", statErr)
	}
	current, err := database.GetProject(p.Name)
	if err != nil || current.ID != p.ID {
		release()
		return nil, errors.New("project registration changed")
	}
	if current.Status == "deleting" {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "docker", "ps", "--all", "--quiet", "--filter", "label=com.docker.compose.project.working_dir="+p.ProjectPath).Output()
		if err != nil {
			release()
			return nil, errors.New("cannot confirm stopped project inventory")
		}
		if len(strings.TrimSpace(string(output))) == 0 {
			return release, nil
		}
	}
	if err := ComposeDown(p.ProjectPath); err != nil {
		release()
		return nil, fmt.Errorf("cannot stop project: %w", err)
	}
	if err := database.UpdateProjectStatus(p.Name, "deleting"); err != nil {
		release()
		return nil, err
	}
	p.Status = "deleting"
	return release, nil
}
