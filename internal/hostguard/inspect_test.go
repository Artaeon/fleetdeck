package hostguard

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture map[string]string

func (f fixture) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name + " " + args[0]
	if name == "ss" {
		key = name + " " + args[len(args)-1]
	}
	v, ok := f[key]
	if !ok {
		return nil, fmt.Errorf("private failure")
	}
	return []byte(v), nil
}
func TestHostChangesAndRecovery(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tmp, "private-name")
	if err := os.WriteFile(path, []byte("private-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	f := fixture{"ss -4": "udp UNCONN 0 0 127.0.0.53%lo:53 0.0.0.0:*\ntcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*", "ss -6": "tcp LISTEN 0 128 *:22 *:*", "docker ps": strings.Repeat("a", 64), "docker inspect": `{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8443"}]}`, "fail2ban-client status": "|- Currently banned: 0\n"}
	b := Inspect(t.Context(), f, Baseline{Watch: []string{tmp}, Docker: true})
	if len(b.Unknown) != 0 || len(b.Current.Ports) != 3 {
		t.Fatal(b)
	}
	data, _ := json.Marshal(b.Current)
	approved, err := Parse(data)
	if err != nil || strings.Contains(string(data), "private-marker") {
		t.Fatal(err)
	}
	run := func() Report { return Inspect(t.Context(), f, approved) }
	if key, _ := run().Alert("node", "de", time.Now()); key != "" {
		t.Fatal("unexpected drift")
	}
	f["ss -6"] = "udp UNCONN 0 0 [::]:5555 [::]:*"
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	v := run()
	key, a := v.Alert("node", "de", time.Now())
	if len(v.Opened) != 1 || len(v.Closed) != 1 || len(v.Changed) != 1 || key == "" || a.Level != "critical" || strings.Contains(a.Message, "private-name") || strings.Contains(a.Message, "5555") {
		t.Fatal(v, a)
	}
	if err := os.WriteFile(path, []byte("another change"), 0600); err != nil {
		t.Fatal(err)
	}
	if k, _ := run().Alert("node", "de", time.Now()); k == key {
		t.Fatal("new evidence suppressed")
	}
	delete(f, "docker inspect")
	f["ss -4"] = "truncated"
	f["fail2ban-client status"] = "unexpected"
	if v := run(); len(v.Unknown) != 3 || v.Banned != -1 {
		t.Fatal(v)
	}
	if err := os.Symlink(path, filepath.Join(tmp, "link")); err != nil {
		t.Fatal(err)
	}
	if len(run().Unknown) != 4 {
		t.Fatal("followed symlink")
	}
}
func TestIncompleteEvidenceCannotClearIncident(t *testing.T) {
	for _, v := range []Report{{Unknown: []string{"baseline"}, Banned: -1}, {Banned: 1}, {Closed: []string{"tcp/0.0.0.0:443"}}} {
		key, a := v.Alert("node", "en", time.Now())
		if key == "" || a.Level == "info" {
			t.Fatal(a)
		}
	}
	for _, raw := range []string{"{}", "null", "{} {}", "{\"version\":2}"} {
		if _, e := Parse([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}

func TestPrivateTimelineAndBanGuidance(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "history.json")
	v := Report{Banned: 1}
	key, a := v.Alert("node", "de", time.Now())
	if !strings.Contains(a.Message, "automatisch") || strings.Contains(a.Message, "Vergleichsstand") {
		t.Fatal(a)
	}
	for i := 0; i < 70; i++ {
		now := time.Unix(int64(i), 0)
		for j := 0; j < 2; j++ {
			if err := Remember(path, now, key+now.String(), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, err := os.ReadFile(path)
	var changes []change
	if err != nil || json.Unmarshal(b, &changes) != nil || len(changes) != 64 || changes[0].At.Unix() != 6 {
		t.Fatal("lost, repeated or unbounded history", err)
	}
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if Remember(path, time.Now(), key, v) == nil {
		t.Fatal("overwrote damaged evidence")
	}
}
