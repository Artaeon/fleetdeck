package server

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPortalRejectsExpiredChainOnReusedConnection(t *testing.T) {
	now := time.Now()
	cert := func(end time.Time) *x509.Certificate {
		return &x509.Certificate{NotBefore: now.Add(-time.Hour), NotAfter: end}
	}
	good, bad := cert(now.Add(time.Hour)), cert(now)
	if currentDeviceChain([][]*x509.Certificate{{good, bad}}, now) || currentDeviceChain([][]*x509.Certificate{{}}, now) || !currentDeviceChain([][]*x509.Certificate{{good, bad}, {good, good}}, now) {
		t.Fatal("chain validity")
	}
	s, _ := setupAuthTestServer(t)
	r := httptest.NewRequest("GET", "https://fleet.example.com/healthz", nil)
	r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{good, bad}}}
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestPortalRefusesAmbiguousBrowserCredentials(t *testing.T) {
	s, _ := setupAuthTestServer(t)
	for _, field := range []string{"Origin", "X-Forwarded-Proto", "Authorization", "session", "state", "form"} {
		body := "token=" + s.apiToken
		if field == "form" {
			body += "&token=other"
		}
		r := httptest.NewRequest("POST", "https://fleet.example.com/login", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		switch field {
		case "session", "state":
			name := s.sessionCookieName()
			if field == "state" {
				name = oidcPendingCookie
			}
			for _, v := range []string{"a", "b"} {
				r.AddCookie(&http.Cookie{Name: name, Value: v})
			}
		case "form":
		default:
			r.Header.Add(field, "https://fleet.example.com")
			r.Header.Add(field, "https://other.invalid")
		}
		w := httptest.NewRecorder()
		s.server.Handler.ServeHTTP(w, r)
		if w.Code != 400 || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s %d", field, w.Code)
		}
	}
}

func TestPortalNeverEvaluatesInlineButtonArguments(t *testing.T) {
	s, _ := setupAuthTestServer(t)
	w := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "https://fleet.example.com/login", nil))
	c := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(c, "script-src 'self';") || !strings.Contains(c, "script-src-attr 'none'") || !strings.Contains(c, "base-uri 'none'") {
		t.Fatal(c)
	}
	inline := regexp.MustCompile(`(?i)\son[a-z]+\s*=|javascript:`)
	if inline.MatchString(appJS + fleetJS + fleetHTML + loginHTML + w.Body.String()) {
		t.Fatal("inline browser code")
	}
	for _, m := range regexp.MustCompile(`data-action="([A-Za-z]+)"`).FindAllStringSubmatch(appJS, -1) {
		if !strings.Contains(appJS, "case '"+m[1]+"':") {
			t.Fatal("unbound action", m[1])
		}
	}
}
