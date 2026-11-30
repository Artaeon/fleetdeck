package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/edge"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/compose"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/deploy"
	"github.com/fleetdeck/fleetdeck/internal/health"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// WebhookConfig holds webhook authentication settings.
type WebhookConfig struct {
	Secret string // HMAC secret for verifying GitHub webhooks
}

// AddWebhookRoutes registers webhook endpoints on the given mux.
func (s *Server) AddWebhookRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/webhook/github", s.handleGitHubWebhook)
	mux.HandleFunc("POST /api/webhook/deploy/{name}", s.requireAuth(s.handleManualDeploy))
}

type githubPushPayload struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Server.OIDC.Enabled {
		writeError(w, http.StatusForbidden, "webhook deployments are disabled on the MFA admin listener; use private CLI automation")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1MB limit
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read body")
		return
	}

	// Verify HMAC signature (required — reject if no secret configured)
	if s.webhookSecret == "" {
		writeError(w, http.StatusForbidden, "webhook secret not configured")
		return
	}
	sig := r.Header.Get("X-Hub-Signature-256")
	if !verifyHMAC(body, sig, s.webhookSecret) {
		writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}

	event := r.Header.Get("X-GitHub-Event")
	if event == "ping" {
		writeJSON(w, map[string]string{"status": "pong"})
		return
	}
	if event != "push" {
		writeJSON(w, map[string]string{"status": "ignored", "event": event})
		return
	}

	var payload githubPushPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	// Find matching project by GitHub repo
	repoName := payload.Repository.FullName
	project := s.findProjectByRepo(repoName)
	if project == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no project for repo %s", repoName))
		return
	}

	// Extract branch name and resolve target environment
	branch := strings.TrimPrefix(payload.Ref, "refs/heads/")
	targetEnv := resolveBranchEnvironment(project, branch)
	if targetEnv == "" {
		writeJSON(w, map[string]string{"status": "ignored", "reason": "branch not mapped"})
		return
	}
	// The legacy deployment runner operates on the registered project path;
	// it cannot select a separate environment safely.
	if targetEnv != "production" {
		writeError(w, http.StatusConflict, "use a bounded release target for staging deployments")
		return
	}

	if !commitIdentity.MatchString(payload.After) {
		writeError(w, http.StatusBadRequest, "invalid deployment commit identity")
		return
	}
	r.SetPathValue("name", project.Name)
	s.auditMutation(w, r, "github-webhook", func(w http.ResponseWriter, r *http.Request) {
		if !s.allowSourceDeployment(w, project.Name) {
			return
		}
		// Dedupe redeliveries by X-GitHub-Delivery. GitHub retries webhooks
		// when our response times out, which is routine for multi-minute
		// deploys — without this check we'd start a second parallel deploy
		// of the same commit every 10 seconds until the first one finished.
		if deliveryID := r.Header.Get("X-GitHub-Delivery"); s.webhookDedup != nil && s.webhookDedup.seenRecently(deliveryID) {
			writeJSON(w, map[string]string{
				"status":   "ignored",
				"reason":   "duplicate delivery",
				"delivery": deliveryID,
			})
			return
		}

		commitSHA := payload.After
		if len(commitSHA) > 12 {
			commitSHA = commitSHA[:12]
		}

		// Start async deployment, tracked via asyncJobs so Shutdown waits
		// for it before closing the DB handle. The context is the server's
		// shutdownCtx, which runDeployment threads through to every
		// exec.CommandContext so a SIGTERM mid-deploy cancels git / docker
		// subprocesses instead of letting them run to completion against
		// a DB that is about to close.
		p := project
		sha := payload.After
		s.goAsyncJob(func(ctx context.Context) { s.runDeployment(ctx, p, sha, commitSHA) })

		writeJSON(w, map[string]string{
			"status":      "deploying",
			"project":     project.Name,
			"commit":      commitSHA,
			"environment": targetEnv,
		})
	})
}

func (s *Server) handleManualDeploy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validProjectName.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid project name")
		return
	}
	p, err := s.db.GetProject(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	if !s.allowSourceDeployment(w, p.Name) {
		return
	}
	proj := p
	s.goAsyncJob(func(ctx context.Context) { s.runDeployment(ctx, proj, "", "manual") })

	writeJSON(w, map[string]string{"status": "deploying", "project": p.Name})
}

// runStep wraps exec.CommandContext with a per-step timeout and
// appends its output to logBuf regardless of outcome. Returns the
// error from the command (including context.DeadlineExceeded on
// timeout) so the caller can decide whether to abort or continue.
//
// The timeout replaces the previous "wait forever" behavior: a hung
// docker daemon or a DNS stall during git pull now produces a clean
// "step X timed out after N" line in the deployment log rather than
// pinning a goroutine until the process exits.
func runStep(ctx context.Context, dir string, timeout time.Duration, logBuf *strings.Builder, name string, args ...string) error {
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if name == "docker" && len(args) >= 2 && args[0] == "compose" && args[1] == "up" {
		if err := edge.Prepare(dir, "", edge.LocalRunner{Context: stepCtx}); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(stepCtx, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		logBuf.Write(out)
		if !strings.HasSuffix(string(out), "\n") {
			logBuf.WriteString("\n")
		}
	}
	if stepCtx.Err() == context.DeadlineExceeded {
		logBuf.WriteString(fmt.Sprintf("(step timed out after %s)\n", timeout.Round(time.Second)))
		return fmt.Errorf("%s timed out after %s", name, timeout.Round(time.Second))
	}
	if ctx.Err() == context.Canceled {
		logBuf.WriteString("(deploy cancelled)\n")
		return fmt.Errorf("deploy cancelled: %w", ctx.Err())
	}
	return err
}

// Per-step timeouts. Generous enough for real workloads (a 1 GB
// docker-image build on a modest VPS takes 5-10 min), tight enough
// that a genuinely hung step doesn't burn a webhook worker slot
// for the life of the process.
const (
	stepTimeoutGitPull      = 2 * time.Minute
	stepTimeoutComposeBuild = 15 * time.Minute
	stepTimeoutComposeUp    = 5 * time.Minute
	stepTimeoutComposeExec  = 10 * time.Minute
	stepTimeoutGitCheckout  = 30 * time.Second
)

func (s *Server) runDeployment(ctx context.Context, p *db.Project, fullSHA, shortSHA string) {
	mu := s.projectMutex(p.Name)
	mu.Lock()
	defer mu.Unlock()

	dep := &db.Deployment{
		ID:        uuid.New().String(),
		ProjectID: p.ID,
		CommitSHA: shortSHA,
		Status:    "deploying",
		StartedAt: time.Now(),
	}
	if err := s.db.CreateDeployment(dep); err != nil {
		log.Printf("cannot reserve deployment: %v", err)
		return
	}
	// Report deployment status to GitHub
	reportStatus := s.reportDeploymentStatus(p.GitHubRepo, fullSHA, "production")
	defer func() {
		reportStatus(dep.Status == "success")
	}()

	var logBuf strings.Builder

	fail := func(message string) {
		logBuf.WriteString(message + "\n")
		s.finishDeployment(dep, "failed", logBuf.String(), p.Name)
	}
	lock, err := deploy.AcquireLock(p.ProjectPath)
	if err != nil {
		if err := s.db.UpdateDeployment(dep.ID, "failed", "Cannot reserve project for deployment."); err != nil {
			log.Printf("cannot complete blocked deployment: %v", err)
		}
		return
	}
	defer lock.Release()
	if err := s.db.UpdateProjectStatus(p.Name, "deploying"); err != nil {
		s.finishDeployment(dep, "failed", "Cannot mark project as deploying.", p.Name)
		return
	}

	lastEvidence, err := s.db.LastRuntimeEvidence(p.ID)
	if err != nil {
		fail("Cannot read previous runtime evidence.")
		return
	}
	previous, err := captureRollback(ctx, p.ProjectPath, lastEvidence)
	if err != nil {
		fail(err.Error())
		return
	}
	sha, err := advanceWebCommit(ctx, p.ProjectPath, fullSHA, &logBuf)
	if err != nil {
		fail(err.Error())
		return
	}
	if err = s.db.SetDeploymentCommit(dep.ID, sha); err != nil {
		fail("Cannot record verified commit.")
		return
	}
	if err = compose.CheckPlan(ctx, p.ProjectPath, ""); err != nil {
		fail("Deployment policy: " + err.Error())
		return
	}
	logBuf.WriteString("Verified source revision: " + sha + "\n")
	// Step 3: docker compose build
	logBuf.WriteString("\n=== Docker Compose Build ===\n")
	if err := runStep(ctx, p.ProjectPath, stepTimeoutComposeBuild, &logBuf, "docker", "compose", "build"); err != nil {
		logBuf.WriteString(fmt.Sprintf("build failed: %v\n", err))
		s.finishDeployment(dep, "failed", logBuf.String(), p.Name)
		return
	}

	// Resolve non-buildable dependencies before freezing all candidate image identities.
	if err := runStep(ctx, p.ProjectPath, stepTimeoutComposeBuild, &logBuf, "docker", "compose", "pull", "--ignore-buildable"); err != nil {
		fail("Cannot prepare dependency images.")
		return
	}
	inspectCtx, cancelInspect := context.WithTimeout(ctx, time.Minute)
	expected, modelSHA, err := candidateImages(inspectCtx, p.ProjectPath, previous.name)
	cancelInspect()
	if err != nil {
		fail(err.Error())
		return
	}
	// Load .fleetdeck.yml hooks
	fdCfg := loadFleetdeckConfig(p.ProjectPath)

	// Step 4a: Run pre-deploy hook from .fleetdeck.yml
	if fdCfg != nil && fdCfg.Hooks.PreDeploy != "" {
		logBuf.WriteString("\n=== Pre-Deploy Hook ===\n")
		logBuf.WriteString(fmt.Sprintf("Running: %s\n", fdCfg.Hooks.PreDeploy))
		if err := runStep(ctx, p.ProjectPath, stepTimeoutComposeExec, &logBuf,
			"docker", "compose", "exec", "-T", "app", "sh", "-c", fdCfg.Hooks.PreDeploy); err != nil {
			logBuf.WriteString(fmt.Sprintf("pre-deploy hook failed: %v\n", err))
			s.finishDeployment(dep, "failed", logBuf.String(), p.Name)
			return
		}
		logBuf.WriteString("Pre-deploy hook completed.\n")
	}

	// Step 4b: docker compose up -d
	logBuf.WriteString("\n=== Docker Compose Up ===\n")
	if err := runStep(ctx, p.ProjectPath, stepTimeoutComposeUp, &logBuf, "docker", "compose", "up", "-d", "--no-build", "--pull", "never", "--remove-orphans"); err != nil {
		logBuf.WriteString(fmt.Sprintf("compose up failed: %v\n", err))
		s.finishWebRecovery(dep, p, previous, &logBuf)
		return
	}

	// Step 5: Health check with rollback
	logBuf.WriteString("\n=== Health Check ===\n")
	report := waitForHealthy(ctx, p.ProjectPath, 30*time.Second)
	if report != nil && report.Healthy {
		logBuf.WriteString("All services healthy.\n")

		// Step 6: Run post-deploy hook from .fleetdeck.yml
		if fdCfg != nil && fdCfg.Hooks.PostDeploy != "" {
			logBuf.WriteString("\n=== Post-Deploy Hook ===\n")
			logBuf.WriteString(fmt.Sprintf("Running: %s\n", fdCfg.Hooks.PostDeploy))
			if err := runStep(ctx, p.ProjectPath, stepTimeoutComposeExec, &logBuf,
				"docker", "compose", "exec", "-T", "app", "sh", "-c", fdCfg.Hooks.PostDeploy); err != nil {
				logBuf.WriteString(fmt.Sprintf("post-deploy hook failed: %v\n", err))
				s.finishWebRecovery(dep, p, previous, &logBuf)
				return
			}
			logBuf.WriteString("Post-deploy hook completed.\n")
		}

		images, err := runningImages(ctx, p.ProjectPath)
		if err != nil || !maps.Equal(expected, images) {
			logBuf.WriteString("Running services do not match the reserved image identities.\n")
			s.finishWebRecovery(dep, p, previous, &logBuf)
			return
		}
		for svc, id := range images {
			fmt.Fprintf(&logBuf, "Verified running image %s %s\n", svc, id)
		}
		logBuf.WriteString("\nDeployment successful!\n")
		s.finishWebDeployment(dep, "success", logBuf.String(), images, modelSHA)
		return
	}

	// Unhealthy — attempt rollback if we have previous state
	if report != nil {
		for _, e := range report.Errors {
			logBuf.WriteString(fmt.Sprintf("  UNHEALTHY: %s\n", e))
		}
	} else {
		logBuf.WriteString("  Could not determine health status.\n")
	}

	s.finishWebRecovery(dep, p, previous, &logBuf)
}

func waitForHealthy(ctx context.Context, dir string, timeout time.Duration) *health.HealthReport {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last *health.HealthReport
	for {
		r, err := health.CheckProjectContext(ctx, dir)
		if err == nil {
			for _, svc := range r.Services {
				if !svc.ReadinessProbe {
					r.Healthy = false
					r.Errors = append(r.Errors, svc.Name+" lacks a readiness probe")
				}
			}
			last = r
			if r.Healthy {
				return r
			}
		} else {
			last = nil
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Server) finishDeployment(dep *db.Deployment, status, logOutput, projectName string) {
	s.finishWebDeployment(dep, status, logOutput, nil, "")
}

func (s *Server) finishWebDeployment(dep *db.Deployment, status, message string, images map[string]string, modelSHA string) {
	projectStatus := "error"
	if status == "success" || len(images) > 0 {
		projectStatus = "running"
	}
	dep.Status = "failed"
	if err := s.db.FinishWebDeployment(dep, status, message, projectStatus, images, modelSHA); err != nil {
		log.Printf("cannot durably finish deployment %s: %v", dep.ID, err)
		return
	}
	dep.Status = status
}

func (s *Server) findProjectByRepo(repoName string) *db.Project {
	if strings.TrimSpace(repoName) == "" {
		return nil
	}
	projects, err := s.db.ListProjects()
	if err != nil {
		return nil
	}
	for _, p := range projects {
		if strings.EqualFold(p.GitHubRepo, repoName) {
			return p
		}
	}
	return nil
}

// resolveBranchEnvironment determines which environment a branch should deploy to.
// Returns "" if the branch is not mapped to any environment.
func resolveBranchEnvironment(p *db.Project, branch string) string {
	// Check explicit branch mappings first
	if p.BranchMappings != "" {
		var mappings map[string]string
		if err := json.Unmarshal([]byte(p.BranchMappings), &mappings); err != nil {
			return ""
		}
		return mappings[branch]
	}

	// Default: main/master -> production
	if branch == "main" || branch == "master" {
		return "production"
	}

	return ""
}

func verifyHMAC(body []byte, signature, secret string) bool {
	if !strings.HasPrefix(signature, "sha256=") {
		return false
	}
	sig, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(sig, expected)
}

// fleetdeckConfig represents the project-level .fleetdeck.yml configuration.
type fleetdeckConfig struct {
	Hooks struct {
		PreDeploy  string `yaml:"pre_deploy"`
		PostDeploy string `yaml:"post_deploy"`
	} `yaml:"hooks"`
}

// loadFleetdeckConfig reads a .fleetdeck.yml file from the project directory
// and returns the parsed configuration.
func loadFleetdeckConfig(projectPath string) *fleetdeckConfig {
	for _, name := range []string{".fleetdeck.yml", "fleetdeck.yml"} {
		data, err := os.ReadFile(filepath.Join(projectPath, name))
		if err != nil {
			continue
		}
		var cfg fleetdeckConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			log.Printf("warning: failed to parse %s: %v", name, err)
			return nil
		}
		return &cfg
	}
	return nil
}
