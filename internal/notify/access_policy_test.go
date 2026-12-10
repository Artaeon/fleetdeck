package notify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExactServiceEvidenceAndRedaction(t *testing.T) {
	fp := "SHA256:" + strings.Repeat("A", 43)
	p := AccessPolicy{Language: "de", Timezone: "Europe/Vienna", Profiles: []AccessProfile{{Account: "reader", Fingerprint: fp, Purpose: "monitoring", Sources: []string{"192.0.2.20"}}}}
	data, _ := json.Marshal(p)
	policy, err := parseAccessPolicy(data)
	if err != nil {
		t.Fatal(err)
	}
	base := "Accepted publickey for reader from 192.0.2.20 port 6522 ssh2: ED25519 " + fp
	for _, c := range []struct{ msg, title, level string }{
		{base, "Überwachung verbunden", "info"}, {strings.Replace(base, ".20 ", ".21 ", 1), "anderer Quelle", "warning"},
		{strings.Replace(base, "reader", "other-reader", 1), "zuordnen", "warning"}, {strings.Replace(base, "AAAAA", "BAAAA", 1), "zuordnen", "warning"},
		{strings.Replace(base, "publickey", "password", 1), "Passwort", "warning"}, {"Accepted keyboard-interactive/pam for reader from 192.0.2.20 port 22 ssh2", "Interaktive", "warning"},
	} {
		e := JournalEntry{UID: "0", Identifier: "sshd", Message: c.msg, Cursor: "private-cursor", Realtime: strconv.FormatInt(time.Date(2025, 7, 5, 5, 0, 0, 0, time.UTC).UnixMicro(), 10)}
		a := summarizeWithPolicy([]JournalEntry{e}, "host", "de", map[string]int64{}, policy)
		if a == nil || !strings.Contains(a.Title, c.title) || a.Level != c.level || !strings.Contains(a.Message, "07:00:00 CEST") {
			t.Fatalf("bad event classification: %#v", a)
		}
		for _, value := range []string{"192.0.2", "reader", "private-cursor", fp} {
			if strings.Contains(a.Title+a.Message, value) {
				t.Fatal("private fields exposed")
			}
		}
	}
	for _, msg := range []string{"Accepted key ED25519 " + fp + " found at /home/reader/.ssh/authorized_keys:1", "Accepted google_authenticator for reader", "Accepted publickey for reader from 192.0.2.20 port 65599 ssh2", "Accepted fake", "Accepted publickey for reader\nfrom 192.0.2.20 port 22 ssh2"} {
		if a := Summarize([]JournalEntry{{UID: "0", Identifier: "sshd", Message: msg}}, "host"); a != nil {
			t.Fatalf("false login: %s", msg)
		}
	}
	a := summarizeWithPolicy([]JournalEntry{{UID: "0", Identifier: "sshd", Message: base}, {UID: "0", Identifier: "sshd", Message: strings.Replace(base, ".20 ", ".21 ", 1)}, {UID: "0", Identifier: "fleetdeck-audit", Message: `{"action":"backup.restore","success":false,"details":"PRIVATE"}`}}, "host", "de", map[string]int64{}, policy)
	if a.Level != "critical" || !strings.Contains(a.Message, "abweichender Herkunft") || strings.Contains(a.Message, "PRIVATE") {
		t.Fatal(a)
	}
}
func TestInvalidAccessPolicyFailsClosed(t *testing.T) {
	valid := `{"language":"de","timezone":"Europe/Vienna","profiles":[]}`
	for _, s := range []string{valid + " {}", strings.Replace(valid, "Europe/Vienna", "Local", 1), strings.Replace(valid, "profiles", "token", 1), `{"language":"xx","timezone":"UTC"}`, strings.Repeat(" ", 33000) + valid} {
		if _, e := parseAccessPolicy([]byte(s)); e == nil {
			t.Fatal("accepted invalid policy")
		}
	}
	a := AccessProfile{Account: "reader", Fingerprint: "SHA256:" + strings.Repeat("B", 43), Purpose: "backup", Sources: []string{"2001:db8::1"}}
	for _, k := range []string{"duplicate", "cidr", "purpose", "scope", "fingerprint", "account"} {
		b := a
		profiles := []AccessProfile{b}
		switch k {
		case "duplicate":
			profiles = append(profiles, b)
		case "cidr":
			profiles[0].Sources = []string{"192.0.2.0/24"}
		case "scope":
			profiles[0].Sources = []string{"fe80::a%en0"}
		case "purpose":
			profiles[0].Purpose = "admin"
		case "fingerprint":
			profiles[0].Fingerprint = "short"
		case "account":
			profiles[0].Account = "root\nname"
		}
		data, _ := json.Marshal(AccessPolicy{Language: "en", Timezone: "UTC", Profiles: profiles})
		if _, e := parseAccessPolicy(data); e == nil {
			t.Fatal(k)
		}
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "profile")
	if e := os.WriteFile(f, []byte(valid), 0666); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{f, "relative", dir + "/../profile"} {
		if _, e := LoadAccessPolicy(p); e == nil {
			t.Fatal("policy in an untrusted tree")
		}
	}
}

func TestRootAndMixedEventsStayVisible(t *testing.T) {
	entries := []JournalEntry{
		{UID: "0", Identifier: "sshd", Message: "Accepted publickey for root from 192.0.2.4 port 1234 ssh2"},
		{UID: "0", Identifier: "sshd", Message: "Failed password for private-name from 192.0.2.8 port 22 ssh2"},
		{UID: "0", Identifier: "fleetdeck-audit", Message: `{"action":"backup.restore","success":false}`},
	}
	a := summarize(entries, "demo", "de", map[string]int64{})
	if a == nil || a.Level != "critical" || !strings.Contains(a.Title, "root") || !strings.Contains(a.Message, "Wiederherstellung") || !strings.Contains(a.Message, "abgewiesenen") || strings.Contains(a.Message, "192.0.2") {
		t.Fatal(a)
	}
}

func TestOfflineExamplesAndPortalActions(t *testing.T) {
	for scenario, level := range map[string]string{"ssh": "warning", "monitoring": "info", "restore": "critical"} {
		a := Example(scenario, "de", time.Now())
		if a == nil || a.Language != "de" || a.Level != level || strings.Contains(a.Message, "192.0.2.") {
			t.Fatal(scenario, a)
		}
	}
	for action, want := range map[string]string{"auth.login": "Dashboard access denied", "operator.denied": "Dashboard access denied", "backup.push.auto": "Offsite copy unconfirmed"} {
		a := Summarize([]JournalEntry{{UID: "0", Identifier: "fleetdeck-audit", Message: `{"action":"` + action + `","success":false,"details":"PRIVATE"}`}}, "node")
		if a == nil || a.Level != "warning" || a.Title != want || strings.Contains(a.Message, "PRIVATE") {
			t.Fatal(action, a)
		}
	}
}
