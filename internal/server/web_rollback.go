package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/compose"
	"github.com/fleetdeck/fleetdeck/internal/db"
)

var errStoppedService = errors.New("existing service is stopped")

var commitIdentity = regexp.MustCompile("^(?:[a-f0-9]{40}|[a-f0-9]{64})$")
var imageIdentity = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

func readCommit(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD^{commit}")
	cmd.Dir = dir
	data, err := cmd.Output()
	sha := strings.TrimSpace(string(data))
	if err != nil || !commitIdentity.MatchString(sha) {
		return "", errors.New("invalid Git revision")
	}
	return sha, nil
}

// Keep resolved configuration (which may contain credentials) in memory only.
type webRollback struct {
	name        string
	fingerprint string
	model       []byte
	images      map[string]string
}

func runningImages(ctx context.Context, dir string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ps := exec.CommandContext(ctx, "docker", "compose", "ps", "--all", "--quiet")
	ps.Dir = dir
	out, err := ps.Output()
	if err != nil {
		return nil, errors.New("cannot read previous container inventory")
	}
	ids := strings.Fields(string(out))
	images := map[string]string{}
	if len(ids) == 0 {
		return images, nil
	}
	if len(ids) > 2048 {
		return nil, errors.New("container inventory exceeds deployment limit")
	}
	args := []string{"inspect", "--format", `{{index .Config.Labels "com.docker.compose.service"}} {{.Image}} {{.State.Status}} {{index .Config.Labels "io.fleetdeck.lifecycle"}}`}
	inspect := exec.CommandContext(ctx, "docker", append(args, ids...)...)
	out, err = inspect.Output()
	if err != nil {
		return nil, errors.New("cannot inspect container image identities")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != len(ids) {
		return nil, errors.New("incomplete container inventory")
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 3 || !imageIdentity.MatchString(fields[1]) {
			return nil, errors.New("invalid container image identity")
		}
		if fields[2] != "running" && !(fields[2] == "exited" && len(fields) == 4 && fields[3] == "oneshot") {
			return nil, errStoppedService
		}
		if old, ok := images[fields[0]]; ok && old != fields[1] {
			return nil, errors.New("replicas have different image identities")
		}
		images[fields[0]] = fields[1]
	}
	return images, nil
}

func captureRollback(ctx context.Context, dir string, evidence *db.RuntimeEvidence) (webRollback, error) {
	result := webRollback{}
	images, err := runningImages(ctx, dir)
	if errors.Is(err, errStoppedService) {
		return result, nil
	}
	if err != nil || len(images) == 0 {
		return result, err
	}
	data, err := compose.Resolved(ctx, dir, "")
	if err != nil {
		return result, err
	}
	result.fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	if evidence != nil && evidence.ModelSHA256 != "" && (evidence.ModelSHA256 != result.fingerprint || !maps.Equal(evidence.Images, images)) {
		return webRollback{}, errors.New("running images or resolved Compose configuration differ from the last verified state; reconcile the project before deploying")
	}
	if err := compose.ValidatePlan(data, dir); err != nil {
		return result, err
	}
	var model map[string]json.RawMessage
	var services map[string]map[string]json.RawMessage
	if json.Unmarshal(data, &model) != nil || json.Unmarshal(model["services"], &services) != nil || len(services) != len(images) {
		return result, errors.New("running services differ from the previous Compose configuration")
	}
	if json.Unmarshal(model["name"], &result.name) != nil || result.name == "" {
		return result, errors.New("previous Compose project has no identity")
	}
	for name, service := range services {
		id, ok := images[name]
		if !ok {
			return result, errors.New("previous runtime image missing")
		}
		delete(service, "build")
		service["image"], _ = json.Marshal(id)
		service["pull_policy"], _ = json.Marshal("never")
	}
	model["services"], err = json.Marshal(services)
	if err != nil {
		return result, err
	}
	data, err = json.Marshal(model)
	if err != nil {
		return result, err
	}
	// Compose interpolates its input a second time. Preserve literal dollars in resolved values.
	result.model = bytes.ReplaceAll(data, []byte("$"), []byte("$$"))
	result.images = images
	return result, nil
}

// Resolve each built or pulled reference before startup. Compose must start those
// exact local images even if a concurrent deployment moves a shared tag.
func candidateImages(ctx context.Context, dir, previousName string) (map[string]string, string, error) {
	data, err := compose.Resolved(ctx, dir, "")
	if err != nil {
		return nil, "", err
	}
	var plan compose.Model
	if json.Unmarshal(data, &plan) != nil || plan.Name == "" || len(plan.Services) == 0 {
		return nil, "", errors.New("invalid candidate Compose model")
	}
	if previousName != "" && previousName != plan.Name {
		return nil, "", errors.New("changing a running Compose project name requires a separate deployment")
	}
	ids := make(map[string]string, len(plan.Services))
	for name, service := range plan.Services {
		ref := service.Image
		if ref == "" && service.Build != nil {
			ref = plan.Name + "-" + name
		}
		if ref == "" {
			return nil, "", fmt.Errorf("missing candidate image for %s", name)
		}
		cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", "--", ref)
		out, err := cmd.Output()
		id := strings.TrimSpace(string(out))
		if err != nil || !imageIdentity.MatchString(id) {
			return nil, "", fmt.Errorf("cannot resolve candidate image for %s", name)
		}
		ids[name] = id
	}
	return ids, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (s *Server) finishWebRecovery(dep *db.Deployment, p *db.Project, old webRollback, log *strings.Builder) {
	if len(old.images) == 0 {
		log.WriteString("Deployment failed; no verified previous runtime configuration available for rollback.\n")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "compose", "--project-directory", p.ProjectPath, "-f", "-", "up", "-d", "--no-build", "--pull", "never", "--remove-orphans")
		cmd.Dir = p.ProjectPath
		cmd.Stdin = bytes.NewReader(old.model)
		if err := cmd.Run(); err != nil {
			log.WriteString("Rollback failed while restoring the previous Compose model.\n")
		} else {
			images, err := runningImages(ctx, p.ProjectPath)
			r := waitForHealthy(ctx, p.ProjectPath, 30*time.Second)
			if err != nil || !maps.Equal(old.images, images) || r == nil || !r.Healthy {
				log.WriteString("Rollback could not verify previous image identities and service health.\n")
			} else {
				for name, id := range images {
					fmt.Fprintf(log, "Restored image %s %s\n", name, id)
				}
				s.finishWebDeployment(dep, "failed", log.String()+"Previous runtime images and health verified. Database contents require their own restore evidence.\n", images, old.fingerprint)
				return
			}
		}
	}
	s.finishDeployment(dep, "failed", log.String(), p.Name)
}

func advanceWebCommit(ctx context.Context, dir, expected string, log *strings.Builder) (string, error) {
	if expected != "" && !commitIdentity.MatchString(expected) {
		return "", errors.New("invalid reserved Git revision")
	}
	ctx, cancel := context.WithTimeout(ctx, stepTimeoutGitPull)
	defer cancel()
	if err := runStep(ctx, dir, stepTimeoutGitPull, log, "git", "fetch", "--no-tags"); err != nil {
		return "", errors.New("Git fetch failed")
	}
	up := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "@{upstream}^{commit}")
	up.Dir = dir
	data, err := up.Output()
	ref := strings.TrimSpace(string(data))
	if err != nil || !commitIdentity.MatchString(ref) {
		return "", errors.New("cannot resolve tracked branch")
	}
	if expected != "" {
		if ref != expected {
			return "", errors.New("tracked branch has advanced beyond reserved commit; no deployment performed")
		}
		ref = expected
	}
	for _, args := range [][]string{{"diff", "--quiet", "HEAD", "--"}, {"merge-base", "--is-ancestor", "HEAD", ref}, {"merge", "--ff-only", ref}} {
		if err := runStep(ctx, dir, stepTimeoutGitPull, log, "git", args...); err != nil {
			return "", errors.New("cannot fast-forward clean project to the reserved commit")
		}
	}
	head, err := readCommit(ctx, dir)
	if err != nil || head != ref {
		return "", errors.New("revision verification failed")
	}
	return head, nil
}
