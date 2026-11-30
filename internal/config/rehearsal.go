package config

import (
	"bytes"
	"fmt"
	"path"
	"path/filepath"
	"regexp"

	"golang.org/x/crypto/ssh"
)

type RehearsalPolicy struct {
	Command   string `toml:"command"`
	WorkerKey string `toml:"worker_key"`
}

func (p RehearsalPolicy) Validate() error {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(p.WorkerKey))
	if !filepath.IsAbs(p.Command) || err != nil || key.Type() != ssh.KeyAlgoED25519 || len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return fmt.Errorf("rehearsal requires an absolute transport command and a pinned Ed25519 worker key")
	}
	return nil
}
func (r ReleaseConfig) CheckSourceDeploy(project string) error {
	for _, t := range r.Targets {
		if t.Project == project && t.Rehearsal != nil {
			return fmt.Errorf("project %s requires an immutable release with a successful recovery rehearsal", project)
		}
	}
	return nil
}

// A Compose entrypoint override selects a single executable inside the image.
var entrypointPath = regexp.MustCompile(`^/[a-zA-Z0-9_./+:-]+$`)

func ValidMigrationEntrypoint(value string) bool {
	return len(value) <= 512 && path.Clean(value) == value && entrypointPath.MatchString(value)
}
