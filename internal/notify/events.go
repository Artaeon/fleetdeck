// Package notify projects trusted host events into minimal notification summaries.
package notify

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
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

	tr := func(en, de string) string {
		if lang == "de" {
			return de
		}
		return en
	}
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
	keys := make([]string, 0, len(counts))
	level := "info"
	for key := range counts {
		keys = append(keys, key)
		if strings.HasSuffix(key, ".failed") || strings.HasSuffix(key, ".rejected") {
			level = "warning"
		}
	}
	sort.Strings(keys)
	var text strings.Builder
	text.WriteString(tr("Events in this batch", "Ereignisse in diesem Zeitraum") + "\n")
	for _, key := range keys {
		label := key
		if lang == "de" {
			switch key {
			case "ssh.login.accepted":
				label = "SSH-Anmeldungen"
			case "ssh.authentication.rejected":
				label = "Abgewiesene SSH-Versuche"
			default:
				label = strings.TrimPrefix(key, "fleetdeck.")
				label = strings.ReplaceAll(label, ".succeeded", " · erfolgreich")
				label = strings.ReplaceAll(label, ".failed", " · fehlgeschlagen")
			}
		}
		fmt.Fprintf(&text, "%s: %d\n", label, counts[key])
	}
	if len(methods) > 0 {
		text.WriteString("\n" + tr("Authentication observed", "Beobachtete Anmeldung") + "\n")
		for _, m := range []struct{ key, en, de string }{{"chain", "Public key + PAM challenge confirmed", "SSH-Schlüssel + PAM-Abfrage bestätigt"}, {"key", "Public key accepted", "SSH-Schlüssel akzeptiert"}, {"pam", "PAM challenge accepted; earlier factor unconfirmed", "PAM-Abfrage akzeptiert · erster Faktor unbelegt"}, {"password", "Password accepted", "Passwort akzeptiert"}, {"other", "Method unspecified", "Methode ungeklärt"}} {
			if n := methods[m.key]; n > 0 {
				fmt.Fprintf(&text, "%d × %s\n", n, tr(m.en, m.de))
			}
		}
	}
	if !first.IsZero() {
		fmt.Fprintf(&text, "\n"+tr("Observed %s", "Beobachtet %s"), first.Format(time.RFC3339))
		if !last.Equal(first) {
			fmt.Fprintf(&text, " – %s", last.Format(time.RFC3339))
		}
		text.WriteString("\n")
	}
	title := tr("Server activity", "Serveraktivität")
	switch {
	case counts["fleetdeck.backup.restore.failed"] > 0:
		level = "critical"
		title = tr("Restore failed", "Wiederherstellung fehlgeschlagen")
		text.WriteString("\n" + tr("Verify the last successful isolated restore and investigate the failed recovery.", "Letzte erfolgreiche Wiederherstellung prüfen und den Fehler im lokalen Protokoll untersuchen."))
	case counts["fleetdeck.backup.create.failed"] > 0:
		title = tr("Backup failed", "Sicherung fehlgeschlagen")
		text.WriteString("\n" + tr("Check the last completed backup and the next scheduled retry.", "Letzte erfolgreiche Sicherung und nächsten Versuch prüfen."))
	case counts["ssh.login.accepted"] > 0 && level == "info":
		title = tr("SSH access accepted", "SSH-Anmeldung erfolgreich")
		if len(counts) == 1 && methods["chain"] == counts["ssh.login.accepted"] {
			title = tr("SSH login · two steps confirmed", "SSH-Anmeldung · zwei Schritte bestätigt")
		}
		text.WriteString("\n" + tr("Match the login time with planned access. Check the private SSH journal if unrecognized.", "Zeitpunkt mit geplanten Zugriffen abgleichen. Bei unbekanntem Zugriff das private SSH-Journal prüfen."))
	case counts["ssh.authentication.rejected"] > 0:
		title = tr("SSH authentication rejected", "SSH-Anmeldung abgewiesen")
		text.WriteString("\n" + tr("Check for repeated attempts in the private SSH journal.", "Wiederholte Versuche im privaten SSH-Journal prüfen."))
	default:
		text.WriteString("\n" + tr("Review the private host audit for affected operations.", "Betroffene Vorgänge im privaten Auditprotokoll prüfen."))
	}
	a := &monitor.Alert{Level: level, Title: title, Message: text.String(), Target: label, Timestamp: now}
	if policy != nil || roles["root"] > 0 {
		a.Title, a.Level, a.Message = operatorMessage(classification, counts, roles, methods, first, last)
	}
	if lastCursor != "" {
		sum := sha256.Sum256([]byte(label + "/" + lastCursor))
		a.Incident = fmt.Sprintf("FD-%x", sum[:6])
	}
	return a
}
