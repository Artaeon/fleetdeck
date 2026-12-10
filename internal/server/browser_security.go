package server

import (
	"crypto/x509"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func requestHTTPS(r *http.Request) bool {
	return r.TLS != nil || (isTrustedProxy(peerIP(r)) && r.Header.Get("X-Forwarded-Proto") == "https")
}

// Cleartext is permitted only for direct loopback access, including an SSH
// tunnel. Forwarding headers must never downgrade a proxied session cookie.
func directLoopback(r *http.Request) bool {
	peer := net.ParseIP(peerIP(r))
	if peer == nil || !peer.IsLoopback() {
		return false
	}
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host"} {
		if r.Header.Get(header) != "" {
			return false
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

func safeTransport(r *http.Request) bool {
	return requestHTTPS(r) || directLoopback(r)
}

func sameOrigin(r *http.Request) bool {
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.User != nil || origin.Host == "" || origin.Path != "" || origin.ForceQuery || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	scheme := "http"
	if requestHTTPS(r) {
		scheme = "https"
	}
	return origin.Scheme == scheme && strings.EqualFold(origin.Host, r.Host)
}

func safeCookieRequest(r *http.Request) bool {
	if !safeTransport(r) {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return sameOrigin(r)
	}
}

// A browser may reuse an HTTP/2 connection long after the TLS handshake.
// Recheck the validity window of a complete verified chain on each request.
func currentDeviceChain(chains [][]*x509.Certificate, now time.Time) bool {
	for _, chain := range chains {
		valid := len(chain) > 0
		for _, cert := range chain {
			if cert == nil || now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

func (s *Server) checkRequestCredentials(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && !currentDeviceChain(r.TLS.VerifiedChains, time.Now()) {
			writeError(w, http.StatusForbidden, "device certificate is no longer valid")
			return
		}
		for _, name := range []string{"Authorization", "Origin", "X-Forwarded-Proto", "X-Forwarded-For", "Sec-Fetch-Site"} {
			if len(r.Header.Values(name)) > 1 {
				writeError(w, http.StatusBadRequest, "ambiguous request headers")
				return
			}
		}
		if len(r.CookiesNamed(s.sessionCookieName())) > 1 || len(r.CookiesNamed(oidcPendingCookie)) > 1 {
			writeError(w, http.StatusBadRequest, "ambiguous browser credentials")
			return
		}
		next.ServeHTTP(w, r)
	})
}
