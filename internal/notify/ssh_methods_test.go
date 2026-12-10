package notify

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSSHMethodProofSurvivesPollAndRequiresSameSession(t *testing.T) {
	at := time.Now().Add(-10 * time.Minute)
	user := "private-user"
	base := JournalEntry{UID: "0", Identifier: "sshd-auth", Boot: strings.Repeat("a", 32), PID: "123", Realtime: strconv.FormatInt(at.UnixMicro(), 10), Message: fmt.Sprintf("Partial publickey for %s from 192.0.2.15 port 12345 ssh2: REDACTED-FINGERPRINT", user)}
	s := relayState{Version: 2, Since: at.Format(time.RFC3339), Partial: map[string]int64{}}
	if a := summarize([]JournalEntry{base}, "node-a", "de", s.Partial); a != nil || len(s.Partial) != 1 {
		t.Fatal(a, s)
	}
	path := filepath.Join(t.TempDir(), "relay.json")
	if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveState(path, &s); err != nil {
		t.Fatal(err)
	}
	final := base
	final.Realtime = strconv.FormatInt(at.Add(time.Second).UnixMicro(), 10)
	final.Message = "Accepted keyboard-interactive/pam for " + user + " from 192.0.2.15 port 12345 ssh2"
	for _, tc := range []string{"same", "pid", "boot", "user", "port", "address", "late", "untrusted", "key", "password"} {
		t.Run(tc, func(t *testing.T) {
			s, err := readState(path)
			if err != nil {
				t.Fatal(err)
			}
			e := final
			switch tc {
			case "pid":
				e.PID = "124"
			case "boot":
				e.Boot = strings.Repeat("b", 32)
			case "user":
				e.Message = strings.Replace(e.Message, user, "other", 1)
			case "address":
				e.Message = strings.Replace(e.Message, "192.0.2.15", "192.0.2.16", 1)
			case "port":
				e.Message = strings.Replace(e.Message, "12345", "12346", 1)
			case "late":
				e.Realtime = strconv.FormatInt(at.Add(6*time.Minute).UnixMicro(), 10)
			case "untrusted":
				e.UID = "1000"
			case "key", "password":
				m := "publickey"
				if tc == "password" {
					m = "password"
				}
				e.Message = strings.Replace(e.Message, "keyboard-interactive/pam", m, 1)
			}
			a := summarize([]JournalEntry{e}, "node-a", "de", s.Partial)
			if tc == "untrusted" {
				if a != nil {
					t.Fatal(a)
				}
				return
			}
			if a == nil || strings.Contains(a.Title, "zwei Schritte bestätigt") != (tc == "same") {
				t.Fatal(a)
			}
			if tc != "same" && tc != "key" && tc != "password" && !strings.Contains(a.Message, "erster Faktor unbelegt") {
				t.Fatal(a)
			}
			raw, _ := os.ReadFile(path)
			for _, v := range []string{"192.0.2.15", user, "REDACTED-FINGERPRINT"} {
				if strings.Contains(string(raw)+a.Message+a.Title, v) {
					t.Fatal("private journal field disclosed")
				}
			}
		})
	}
}
