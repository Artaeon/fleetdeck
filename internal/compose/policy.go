package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ServiceModel struct {
	Image  string            `json:"image"`
	Labels map[string]string `json:"labels"`
	Build  *struct {
		Context    string `json:"context"`
		Dockerfile string `json:"dockerfile"`
	} `json:"build"`
	Volumes []struct {
		Type     string `json:"type"`
		Source   string `json:"source"`
		ReadOnly bool   `json:"read_only"`
	} `json:"volumes"`
	Privileged  bool              `json:"privileged"`
	NetworkMode string            `json:"network_mode"`
	PID         string            `json:"pid"`
	IPC         string            `json:"ipc"`
	Devices     []json.RawMessage `json:"devices"`
	CapAdd      []string          `json:"cap_add"`
	SecurityOpt []string          `json:"security_opt"`
}
type Model struct {
	Name     string                  `json:"name"`
	Services map[string]ServiceModel `json:"services"`
}

func ValidateRuntime(m Model, stage string) error {
	for name, s := range m.Services {
		if s.Privileged || s.NetworkMode == "host" || s.PID == "host" || s.IPC == "host" || len(s.Devices) > 0 || len(s.CapAdd) > 0 {
			return fmt.Errorf("service %s requests privileged host access; use a separately reviewed deployment", name)
		}
		for _, option := range s.SecurityOpt {
			if strings.Contains(option, "unconfined") {
				return fmt.Errorf("service %s disables runtime confinement", name)
			}
		}
		for _, v := range s.Volumes {
			if v.Type == "bind" {
				rel, err := filepath.Rel(stage, v.Source)
				if err != nil || !filepath.IsLocal(rel) || rel == "." {
					return fmt.Errorf("service %s bind mount escapes its project", name)
				}
				if filepath.Base(v.Source) == "docker.sock" {
					return fmt.Errorf("service %s requests Docker socket access", name)
				}
			}
		}
		if s.Build != nil {
			rel, err := filepath.Rel(stage, s.Build.Context)
			if err != nil || !filepath.IsLocal(rel) {
				return fmt.Errorf("service %s build context escapes its project", name)
			}
		}
	}
	return nil
}

// Resolved reads the effective model, which can contain secrets. Never log its contents.
func Resolved(ctx context.Context, dir, file string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"compose"}
	if file != "" {
		args = append(args, "-f", file)
	}
	cmd := exec.CommandContext(ctx, "docker", append(args, "config", "--format", "json")...)
	cmd.Dir = dir
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	const max = 8 << 20
	data, err := io.ReadAll(io.LimitReader(pipe, max+1))
	if err != nil || len(data) > max {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil || len(data) > max {
		return nil, fmt.Errorf("cannot read resolved Compose configuration")
	}
	return bytes.TrimSpace(data), nil
}

func CheckPlan(ctx context.Context, dir, file string) error {
	data, err := Resolved(ctx, dir, file)
	if err != nil {
		return err
	}
	return ValidatePlan(data, dir)
}

func ValidatePlan(data []byte, dir string) error {
	var m Model
	if json.Unmarshal(data, &m) != nil || len(m.Services) == 0 {
		return fmt.Errorf("invalid resolved Compose model")
	}
	return ValidateRuntime(m, dir)
}
