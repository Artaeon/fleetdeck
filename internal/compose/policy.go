package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ServiceModel struct {
	Image       string `json:"image"`
	User        string `json:"user"`
	ReadOnly    bool   `json:"read_only"`
	Healthcheck *struct {
		Test    []string
		Disable bool
	} `json:"healthcheck"`
	Ports []struct {
		HostIP    string `json:"host_ip"`
		Target    int
		Published string
		Protocol  string
	} `json:"ports"`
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
	Volumes map[string]struct {
		DriverOpts map[string]string `json:"driver_opts"`
	} `json:"volumes"`
	Name     string                  `json:"name"`
	Services map[string]ServiceModel `json:"services"`
}

// Resolve existing path components, including symlinks in the parent of a
// not-yet-created mount. The project directory itself may have a canonical alias.
func projectPath(stage, path string, allowRoot bool) bool {
	rel, err := filepath.Rel(stage, path)
	if err != nil || !filepath.IsLocal(rel) || (!allowRoot && rel == ".") {
		return false
	}
	root, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return false
	}
	for current := path; ; current = filepath.Dir(current) {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			rel, err = filepath.Rel(root, resolved)
			return err == nil && filepath.IsLocal(rel)
		}
		if !os.IsNotExist(err) || current == stage || current == filepath.Dir(current) {
			return false
		}
		if info, err := os.Lstat(current); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
}

func ValidateRuntime(m Model, stage string) error {
	for name, v := range m.Volumes {
		if len(v.DriverOpts) > 0 {
			return fmt.Errorf("volume %s uses host-specific driver options and requires separate review", name)
		}
	}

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
				if !projectPath(stage, v.Source, false) {
					return fmt.Errorf("service %s bind mount escapes its project", name)
				}
				if filepath.Base(v.Source) == "docker.sock" {
					return fmt.Errorf("service %s requests Docker socket access", name)
				}
			}
		}
		if s.Build != nil {
			if !projectPath(stage, s.Build.Context, true) {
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
