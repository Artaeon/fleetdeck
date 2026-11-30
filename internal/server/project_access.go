package server

import (
	"context"
	"github.com/fleetdeck/fleetdeck/internal/audit"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
		return s.hasProjectGrant(groups, name, "production") || (s.stagingOnly(name) && s.hasProjectGrant(groups, name, "staging"))
	}
	return false
}

// A staging operator may act only on a project bound exclusively to staging
// targets in operator-owned release configuration.
func (s *Server) stagingOnly(name string) bool {
	found := false
	for _, target := range s.cfg.Release.Targets {
		if target.Project != name {
			continue
		}
		if target.Environment != "staging" {
			return false
		}
		found = true
	}
	return found
}

func (s *Server) authenticatedRequest(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, entry sessionEntry) {
	if s.cfg.Server.OIDC.Enabled && !s.cfg.Fleet.Enabled {
		if !slices.Contains(entry.groups, s.cfg.Server.OIDC.AdminGroup) && !s.permitProject(r, entry.groups) {
			writeError(w, 403, "operation outside project permissions")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), operatorKey{}, entry))
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.URL.Path == "/logout" || !s.cfg.Audit.Enabled {
		next(w, r)
		return
	}
	actor := entry.subject
	if actor == "" {
		actor = "admin-token"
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
