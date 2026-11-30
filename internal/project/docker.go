package project

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/compose"
	"github.com/fleetdeck/fleetdeck/internal/edge"
	"os/exec"
	"strings"
)

type ContainerStatus struct {
	Name   string
	State  string
	Status string
}

func ComposeUp(projectPath string) error {
	if err := compose.CheckPlan(context.Background(), projectPath, ""); err != nil {
		return fmt.Errorf("docker compose up: %w", err)
	}
	if err := edge.Prepare(projectPath, "", edge.LocalRunner{}); err != nil {
		return err
	}
	cmd := exec.Command("docker", "compose", "up", "-d")
	cmd.Dir = projectPath
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose up: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func ComposeDown(projectPath string) error {
	cmd := exec.Command("docker", "compose", "down")
	cmd.Dir = projectPath
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose down: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func ComposeRestart(projectPath string) error {
	cmd := exec.Command("docker", "compose", "restart")
	cmd.Dir = projectPath
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker compose restart: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func ComposeLogs(projectPath string, service string, tail int, follow bool) *exec.Cmd {
	args := []string{"compose", "logs"}
	if service != "" {
		args = append(args, service)
	}
	if tail > 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", tail))
	}
	if follow {
		args = append(args, "--follow")
	}

	cmd := exec.Command("docker", args...)
	cmd.Dir = projectPath
	return cmd
}

func ComposePS(projectPath string) ([]ContainerStatus, error) {
	cmd := exec.Command("docker", "compose", "ps", "--format", "json")
	cmd.Dir = projectPath
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose ps: %w", err)
	}

	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}

	var containers []ContainerStatus
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		var c struct {
			Name   string `json:"Name"`
			State  string `json:"State"`
			Status string `json:"Status"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			continue
		}
		containers = append(containers, ContainerStatus{
			Name:   c.Name,
			State:  c.State,
			Status: c.Status,
		})
	}

	return containers, nil
}

// CountContainersE reports how many of a project's containers are running and
// how many exist, surfacing the underlying docker error. Callers that must not
// treat a failed query as "stopped" (e.g. `sync --fix`) should use this: a
// docker daemon that is down or busy returns an error here, which is different
// from a project that genuinely has zero running containers.
func CountContainersE(projectPath string) (running, total int, err error) {
	containers, err := ComposePS(projectPath)
	if err != nil {
		return 0, 0, err
	}
	total = len(containers)
	for _, c := range containers {
		if c.State == "running" {
			running++
		}
	}
	return running, total, nil
}

func CountContainers(projectPath string) (running, total int) {
	running, total, _ = CountContainersE(projectPath)
	return
}
