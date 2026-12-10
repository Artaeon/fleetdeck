// Package notify projects trusted host events into minimal notification summaries.
package notify

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

type JournalEntry struct {
	Boot       string `json:"_BOOT_ID"`
	PID        string `json:"_PID"`
	Cursor     string `json:"__CURSOR"`
	Realtime   string `json:"__REALTIME_TIMESTAMP"`
	UID        string `json:"_UID"`
	Identifier string `json:"SYSLOG_IDENTIFIER"`
	Message    string `json:"MESSAGE"`
}

var eventName = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// Classify deliberately excludes raw log text, usernames, addresses, command
// arguments, tokens and audit Details from external notifications.
func Classify(entry JournalEntry) string {
	if entry.UID != "0" {
		return ""
	}
	switch entry.Identifier {
	case "sshd", "sshd-session", "sshd-auth":
		if _, _, _, _, ok := finalLogin(entry.Message); ok {
			return "ssh.login.accepted"
		}
		for _, prefix := range []string{"Failed ", "Invalid user ", "error: PAM: Authentication failure", "maximum authentication attempts exceeded"} {
			if strings.HasPrefix(entry.Message, prefix) {
				return "ssh.authentication.rejected"
			}
		}
	case "fleetdeck-audit":
		var event struct {
			Action  string `json:"action"`
			Success *bool  `json:"success"`
		}
		if json.Unmarshal([]byte(entry.Message), &event) == nil && event.Success != nil && eventName.MatchString(event.Action) {
			if *event.Success {
				return "fleetdeck." + event.Action + ".succeeded"
			}
			return "fleetdeck." + event.Action + ".failed"
		}
	}
	return ""
}

func Summarize(entries []JournalEntry, label string) *monitor.Alert {
	return summarize(entries, label, "en", map[string]int64{})
}

func summarize(entries []JournalEntry, label, lang string, partial map[string]int64) *monitor.Alert {
	return summarizeWithPolicy(entries, label, lang, partial, nil)
}
func summarizeWithPolicy(entries []JournalEntry, label, lang string, partial map[string]int64, policy *AccessPolicy) *monitor.Alert {
	classification := policy
	if classification == nil {
		classification = &AccessPolicy{Language: lang, Timezone: "UTC", location: time.UTC}
	}
	roles := map[string]int{}

	methods := map[string]int{}
	counts := map[string]int{}
	var first, last time.Time
	var lastCursor string
	now := time.Now().UTC()
	for _, entry := range entries {
		if method := sshMethod(entry, partial); method != "" {
			methods[method]++
		}
		if kind := Classify(entry); kind != "" {
			counts[kind]++
			if kind == "ssh.login.accepted" {
				roles[classification.role(entry)]++
			}
			lastCursor = entry.Cursor
			if us, err := strconv.ParseInt(entry.Realtime, 10, 64); err == nil && us > 0 {
				at := time.UnixMicro(us).UTC()
				if !at.After(now.Add(30 * time.Second)) {
					if first.IsZero() || at.Before(first) {
						first = at
					}
					if at.After(last) {
						last = at
					}
				}
			}
		}
	}
	if len(counts) == 0 {
		return nil
	}
	title, level, message := operatorMessage(classification, counts, roles, methods, first, last)
	a := &monitor.Alert{Language: classification.Language, Level: level, Title: title, Message: message, Target: label, Timestamp: now}
	if lastCursor != "" {
		sum := sha256.Sum256([]byte(label + "/" + lastCursor))
		a.Incident = fmt.Sprintf("FD-%x", sum[:6])
	}
	return a
}
