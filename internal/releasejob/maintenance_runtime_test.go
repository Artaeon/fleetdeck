package releasejob

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fleetdeck/fleetdeck/internal/config"
)

type writerCommands struct {
	mode    string
	stopped bool
	calls   int
}

func (s *writerCommands) Run(_ context.Context, _ string, exe string, args ...string) (string, error) {
	s.calls++
	if exe != "docker" {
		return "", errors.New("unexpected executable")
	}
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	last := args[len(args)-1]
	if args[0] == "inspect" {
		if last == b {
			return "target-example|db|running", nil
		}
		label := "target-example|api|"
		if s.mode == "foreign" {
			label = "other|api|"
		}
		if s.stopped && s.mode != "running" {
			return label + "exited", nil
		}
		return label + "running", nil
	}
	if len(args) < 8 || !slices.Equal(args[:3], []string{"compose", "--project-name", "target-example"}) {
		return "", errors.New("expected explicit project")
	}
	switch args[5] {
	case "ps":
		if last == "db" {
			if s.stopped && s.mode == "changed-db" {
				return strings.Repeat("c", 64), nil
			}
			return b, nil
		}
		if last != "api" {
			return "", errors.New("unapproved service lookup")
		}
		if s.mode == "absent" {
			return "", nil
		}
		return a, nil
	case "stop":
		if !slices.Equal(args[6:], []string{"--timeout", "30", "api"}) {
			return "", errors.New("unexpected stop scope")
		}
		s.stopped = true
		return "", nil
	}
	return "", errors.New("unknown command")
}
func TestNativeMaintenanceWriterFreezeAndDatabaseIsolation(t *testing.T) {
	for _, mode := range []string{"ok", "absent", "foreign", "running", "changed-db", "database-request", "unlisted-image"} {
		t.Run(mode, func(t *testing.T) {
			r, _, _, _ := composeRuntimeHarness(t)
			j := validMaintenance(t)
			j.Target.ID = "target-example"
			p := r.config.Release.Targets[j.Target.ID]
			j.Target.Profile = p.Profile
			j.HealthProfile = p.HealthProfile
			p.ImageRepositories = map[string]string{"api": strings.Split(j.Images[0].Reference, "@")[0]}
			p.Maintenance = &config.ReleaseMaintenanceConfig{GuardCommand: "/bin/guard", BackupCommand: "/bin/backup", DatabaseService: "db", MigratorService: "migrate-once", WriterServices: []string{"api"}}
			if mode == "database-request" {
				p.Maintenance.WriterServices = []string{"db"}
			}
			if mode == "unlisted-image" {
				p.ImageRepositories["api"] = "elsewhere.invalid/api"
			}
			r.config.Release.Targets[j.Target.ID] = p
			c := &writerCommands{mode: mode}
			r.commands = c
			err := r.StopAndCheckWriters(context.Background(), j)
			if (err == nil) != (mode == "ok") {
				t.Fatalf("unexpected result: %v", err)
			}
			if (mode == "absent" || mode == "foreign" || mode == "database-request" || mode == "unlisted-image") && c.stopped {
				t.Fatal("unapproved stop")
			}
			if (mode == "database-request" || mode == "unlisted-image") && c.calls != 0 {
				t.Fatal("executed with invalid host constraints")
			}
		})
	}
}
