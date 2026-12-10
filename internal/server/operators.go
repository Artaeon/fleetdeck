package server

import (
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/audit"
	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
)

// The file belongs to this dashboard's single configured issuer. One device
// may represent only one subject. An empty file explicitly denies everyone.
var bindingHash = regexp.MustCompile("^[a-f0-9]{64}$")

func readOperators(path string) (map[string]string, error) {
	data, err := deliverystate.ReadOwned(path, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("private operator bindings unavailable")
	}
	grants := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 2 || !bindingHash.MatchString(fields[0]) || !bindingHash.MatchString(fields[1]) || grants[fields[1]] != "" {
			return nil, fmt.Errorf("invalid or duplicate personal device binding")
		}
		grants[fields[1]] = fields[0]
	}
	return grants, nil
}

func (s *Server) ConfigureOperators(path string) error {
	if path == "" {
		return nil
	}
	o := s.cfg.Server.OIDC
	t := s.server.TLSConfig
	if !filepath.IsAbs(path) || !o.Enabled || o.AuthenticationMethod == "mfa" || t == nil || t.ClientAuth != tls.RequireAndVerifyClientCert || t.VerifyConnection == nil {
		return fmt.Errorf("personal operator bindings require an absolute path, verified device TLS and WebAuthn OIDC")
	}
	if _, err := readOperators(path); err != nil {
		return err
	}
	s.operatorFile = path
	return nil
}

func subjectHash(subject string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(subject))) }
func (s *Server) operatorAllowed(subject, device string) bool {
	if s.operatorFile == "" {
		return true
	}
	grants, err := readOperators(s.operatorFile)
	return err == nil && subject != "" && device != "" && grants[device] == subjectHash(subject)
}

// Re-read the mapping on every authenticated browser request, including
// requests on existing connections. A rejected session cannot be replayed.
func (s *Server) browserAuthorized(r *http.Request, token string) bool {
	device := requestDevice(r)
	if !s.cfg.Server.OIDC.Enabled {
		return s.operatorFile == "" && s.sessions.validForDevice(token, device)
	}
	id, ok := s.sessions.identity(token, device)
	if !ok {
		return false
	}
	if !s.operatorAllowed(id.subject, device) {
		s.sessions.revoke(token)
		audit.Log("operator.denied", "", "personal device binding unavailable", false)
		return false
	}
	return true
}

func (s *Server) auditMutation(next http.HandlerFunc, w http.ResponseWriter, r *http.Request, token string) {
	if !s.cfg.Server.OIDC.Enabled || r.Method == http.MethodGet || r.Method == http.MethodHead {
		next(w, r)
		return
	}
	id, ok := s.sessions.identity(token, requestDevice(r))
	if !ok {
		writeError(w, 401, "sign in again")
		return
	}
	sw := &statusResponseWriter{ResponseWriter: w, statusCode: 200}
	next(sw, r)
	// Route templates exclude request bodies, URL values, session IDs and names.
	audit.Log("operator.request", "", fmt.Sprintf("actor=%s route=%s status=%d", subjectHash(id.subject), r.Pattern, sw.statusCode), sw.statusCode < 400)
}
