package server

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLivePersonalOperatorRevocation(t *testing.T) {
	f := setupOIDCFixture(t)
	s := f.server
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "operators")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	if s.ConfigureOperators(file) == nil {
		t.Fatal("enabled without device verification")
	}
	s.server.TLSConfig = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, VerifyConnection: func(tls.ConnectionState) error { return nil }}
	if err := s.ConfigureOperators(file); err != nil {
		t.Fatal(err)
	}
	req := func(raw string) *http.Request {
		r := httptest.NewRequest("GET", "https://admin.example.invalid/", nil)
		cert := &x509.Certificate{Raw: []byte(raw), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}, VerifiedChains: [][]*x509.Certificate{{cert}}}
		return r
	}
	a, b := req("one"), req("two")
	grantA, grantB := subjectHash("a")+" "+requestDevice(a)+"\n", subjectHash("b")+" "+requestDevice(b)+"\n"
	write(grantA + grantB)
	if s.operatorAllowed("a", requestDevice(b)) || !s.operatorAllowed("a", requestDevice(a)) {
		t.Fatal("crossed identities")
	}
	for user, r := range map[string]*http.Request{"a": a, "b": b} {
		session, err := s.sessions.createIdentity(requestDevice(r), user, time.Now().Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: s.sessionCookieName(), Value: session})
	}
	allowed := func(r *http.Request) bool {
		w := httptest.NewRecorder()
		s.server.Handler.ServeHTTP(w, r)
		return w.Code == 200
	}
	if !allowed(a) || !allowed(b) {
		t.Fatal("valid session denied")
	}
	write(grantB)
	if allowed(a) || !allowed(b) {
		t.Fatal("revocation scope")
	}
	write(grantA + grantB)
	if allowed(a) {
		t.Fatal("revoked session resurrected")
	}
	write(grantB + grantB)
	if allowed(b) {
		t.Fatal("ambiguous device file accepted")
	}
	write(grantB)
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if s.operatorAllowed("b", requestDevice(b)) {
		t.Fatal("insecure file accepted")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if s.operatorAllowed("b", requestDevice(b)) {
		t.Fatal("missing policy allowed")
	}
}
func TestOIDCCallbackRequiresPersonalBinding(t *testing.T) {
	f := setupOIDCFixture(t)
	f.server.operatorFile = filepath.Join(t.TempDir(), "absent")
	state, cookie := f.begin(t)
	w := f.callback(state, cookie)
	if w.Code != 401 || strings.Contains(w.Header().Get("Set-Cookie"), f.server.sessionCookieName()+"=") {
		t.Fatal("missing mapping created a session")
	}
}

func TestPreparePersonalBinding(t *testing.T) {
	ca := issueTestCertificate(t, nil, "ca", false)
	other := issueTestCertificate(t, nil, "ca", false)
	leaf := issueTestCertificate(t, &ca, "client", false)
	bad := issueTestCertificate(t, &ca, "client", true)
	server := issueTestCertificate(t, &ca, "server", false)
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cert, root := read(leaf.certFile), read(ca.certFile)
	row, err := OperatorBinding("subject", cert, root)
	if err != nil || row != subjectHash("subject")+" "+fmtDevice(leaf) {
		t.Fatal("wrong personal mapping", err)
	}
	for _, c := range []struct {
		sub     string
		key, ca []byte
	}{
		{"", cert, root}, {"other\nsubject", cert, root}, {"a", append(cert, cert...), root}, {"a", read(leaf.keyFile), root}, {"a", cert, read(other.certFile)}, {"a", read(bad.certFile), root}, {"a", read(server.certFile), root}, {"a", root, root},
	} {
		if _, err := OperatorBinding(c.sub, c.key, c.ca); err == nil {
			t.Fatal("unsafe candidate")
		}
	}
}
