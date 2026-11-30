package server

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/releasejob"
)

type operatorKey struct{}

func (s *Server) hasProjectGrant(groups []string, project, role string) bool {
	for _, grant := range s.cfg.Server.OIDC.ProjectGrants {
		if (project == "" || grant.Project == project) && (role == "" || grant.Role == role) && slices.Contains(groups, grant.Group) {
			return true
		}
	}
	return false
}

func (s *Server) scopedProjects(r *http.Request) ([]string, bool) {
	entry, ok := r.Context().Value(operatorKey{}).(sessionEntry)
	return entry.groups, ok && !slices.Contains(entry.groups, s.cfg.Server.OIDC.AdminGroup)
}

// Match registered patterns rather than user-supplied paths. New operations
// remain available only to full administrators until reviewed individually.
func (s *Server) permitProject(r *http.Request, groups []string) bool {
	switch r.Pattern {
	case "POST /logout", "GET /api/projects", "GET /api/access":
		return true
	}
	name := r.PathValue("name")
	if name == "" || !s.hasProjectGrant(groups, name, "") {
		return false
	}
	switch r.Pattern {
	case "GET /api/projects/{name}", "GET /api/projects/{name}/health", "GET /api/projects/{name}/environments", "GET /api/projects/{name}/backups", "GET /api/projects/{name}/deployments":
		return true
	case "POST /api/projects/{name}/backup/{id}/restore":
		return s.hasProjectGrant(groups, name, "restore")
	case "POST /api/projects/{name}/deploy", "POST /api/webhook/deploy/{name}", "POST /api/projects/{name}/start", "POST /api/projects/{name}/restart", "POST /api/projects/{name}/stop":
		return s.hasProjectGrant(groups, name, "production")
	case "POST /api/projects/{name}/staging-release":
		return s.hasProjectGrant(groups, name, "staging")
	}
	return false
}

type projectReleaseStore struct{ server *Server }

func (store projectReleaseStore) GetReleaseProject(name string) (releasejob.Project, error) {
	p, err := store.server.db.GetProject(name)
	if err != nil {
		return releasejob.Project{}, err
	}
	return releasejob.Project{Name: p.Name, Path: p.ProjectPath}, nil
}

// Submit an existing bounded release manifest to an operator-configured staging target.
func (s *Server) handleStagingRelease(w http.ResponseWriter, r *http.Request) {
	request, err := releasejob.Decode(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, 400, "invalid release manifest")
		return
	}
	policy, err := releasejob.ReceiverPolicy(s.cfg, request.Target.ID)
	if err != nil || policy.Project != r.PathValue("name") || releasejob.ValidateReceived(request, request.Target.ID, policy) != nil {
		writeError(w, 403, "manifest outside staging target policy")
		return
	}
	select {
	case s.deploySem <- struct{}{}:
		defer func() { <-s.deploySem }()
	default:
		writeError(w, http.StatusTooManyRequests, "deployment capacity reached")
		return
	}
	runtime := releasejob.NewComposeRuntime(s.cfg, projectReleaseStore{s})
	result, err := releasejob.NewExecutor(s.db, runtime).Execute(r.Context(), request)
	if err != nil {
		writeError(w, 409, "staging release did not complete: "+result.ErrorCode)
		return
	}
	writeJSON(w, result)
}

func (s *Server) authenticatedRequest(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, entry sessionEntry) {
	if s.cfg.Server.OIDC.Enabled && !s.cfg.Fleet.Enabled {
		if !slices.Contains(entry.groups, s.cfg.Server.OIDC.AdminGroup) && !s.permitProject(r, entry.groups) {
			writeError(w, 403, "operation outside project permissions")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), operatorKey{}, entry))
	}
	actor := entry.subject
	if actor == "" {
		actor = "admin-token"
	}
	s.auditMutation(w, r, actor, next)
}

func (s *Server) auditMutation(w http.ResponseWriter, r *http.Request, actor string, next http.HandlerFunc) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.URL.Path == "/logout" || !s.cfg.Audit.Enabled {
		next(w, r)
		return
	}
	target := r.PathValue("name")
	operation := strings.TrimPrefix(r.Pattern, r.Method+" ")
	if err := audit.Request(actor, target, operation, requestIDFromContext(r.Context()), "requested"); err != nil {
		if s.cfg.Audit.RequireAcknowledgement {
			writeError(w, 503, "audit journal unavailable")
			return
		}
		log.Printf("audit request record unavailable for request %s", requestIDFromContext(r.Context()))
	}
	result := &auditResponse{ResponseWriter: w, code: 200}
	next(result, r)
	if err := audit.Request(actor, target, operation, requestIDFromContext(r.Context()), strconv.Itoa(result.code)); err != nil {
		log.Printf("audit completion write failed for request %s", requestIDFromContext(r.Context()))
	}
}

type auditResponse struct {
	http.ResponseWriter
	code int
}

func (w *auditResponse) WriteHeader(code int) { w.code = code; w.ResponseWriter.WriteHeader(code) }
