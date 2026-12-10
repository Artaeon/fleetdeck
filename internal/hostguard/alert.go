package hostguard

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

// Findings share an incident until all required observations are current.
// Missing evidence never closes an incident. Only counts and fixed text leave
// the host. A changed file changes the digest even if the count stays equal.
func (v Report) Alert(label, lang string, now time.Time) (string, monitor.Alert) {
	tr := func(en, de string) string {
		if lang == "de" {
			return de
		}
		return en
	}
	if v.Banned < 0 && len(v.Unknown) == 0 {
		v.Unknown = []string{"sshd-jail"}
	}
	a := monitor.Alert{Language: lang, Target: label, Timestamp: now, Level: "warning"}
	var facts, actions []string
	if n := len(v.Changed); n > 0 {
		a.Level = "critical"
		facts = append(facts, fmt.Sprintf(tr("Changed or unreadable access and configuration paths · %d", "Geänderte oder nicht lesbare Zugriffs- und Konfigurationspfade · %d"), n))
		actions = append(actions, tr("Compare with approved changes from a trusted console. If unexplained, preserve evidence and revoke affected access.", "Über eine vertrauenswürdige Konsole mit freigegebenen Änderungen abgleichen. Bei ungeklärten Änderungen Belege sichern und betroffene Zugänge sperren."))
	}
	if n := len(v.Opened); n > 0 {
		facts = append(facts, fmt.Sprintf(tr("New network bindings · %d. Internet reachability is unverified.", "Neue Netzwerkbindungen · %d. Die Erreichbarkeit aus dem Internet ist ungeklärt."), n))
		actions = append(actions, tr("Check the owner, container publishing and firewall before approving a port.", "Dienst, Containerfreigabe und Firewall prüfen, bevor du einen Port freigibst."))
	}
	if n := len(v.Closed); n > 0 {
		facts = append(facts, fmt.Sprintf(tr("Expected bindings not observed · %d", "Erwartete Netzwerkbindungen fehlen · %d"), n))
	}
	if n := len(v.Unknown); n > 0 {
		facts = append(facts, fmt.Sprintf(tr("Incomplete checks · %d", "Unvollständige Prüfungen · %d"), n))
		if v.Banned < 0 {
			facts = append(facts, tr("SSH blocking could not be verified.", "Der Status der automatischen SSH-Sperren ist unbekannt."))
		}
	}
	if v.Banned > 0 {
		facts = append(facts, fmt.Sprintf(tr("Current SSH bans reported by Fail2ban · %d", "Aktive SSH-Sperren laut Fail2ban · %d"), v.Banned))
	}
	switch {
	case len(v.Changed) > 0:
		a.Title = tr("Review changes to protected files", "Geschützte Dateien prüfen")
	case len(v.Opened) > 0:
		a.Title = tr("Unexpected network port", "Unerwartete Portfreigabe")
	case len(v.Unknown) > 0:
		a.Title = tr("Host check incomplete", "Serverprüfung unvollständig")
	case len(v.Closed) > 0:
		a.Title = tr("Expected network binding missing", "Erwarteter Port fehlt")
	case v.Banned > 0:
		a.Title = tr("Temporary SSH blocks active", "Temporäre SSH-Sperren aktiv")
	default:
		a.Title = tr("Host checks match the baseline again", "Server entspricht wieder dem Vergleichsstand")
		a.Level = "info"
		a.Message = tr("The configured checks match again. Keep investigating any earlier sign of compromise.", "Die eingerichteten Prüfungen stimmen wieder überein. Einen früheren Verdacht auf einen Einbruch bitte weiter untersuchen.")
		return "", a
	}
	if len(v.Closed) > 0 {
		actions = append(actions, tr("Check the expected service and the completeness of the scan.", "Erwarteten Dienst und Vollständigkeit der Prüfung kontrollieren."))
	}
	if len(v.Unknown) > 0 {
		actions = append(actions, tr("Find the missing check in latest.json and repeat it before closing the incident.", "In latest.json nachsehen, welche Prüfung fehlt. Vor Abschluss des Vorfalls erneut prüfen."))
	}
	if v.Banned > 0 {
		actions = append(actions, tr("Blocks expire automatically. Check repeated attempts and any successful logins in the private SSH log.", "Die Sperren laufen automatisch ab. Bei wiederholten Versuchen im privaten SSH-Protokoll auch nach erfolgreichen Anmeldungen sehen."))
	}
	if len(v.Opened)+len(v.Changed)+len(v.Closed) > 0 {
		actions = append(actions, tr("Review the private host report. Update the baseline only after verification.", "Details im privaten Serverbericht prüfen. Den Vergleichsstand erst nach Klärung ändern."))
	}
	a.Message = tr("What changed", "Was aufgefallen ist") + "\n" + strings.Join(facts, "\n") + "\n\n" + tr("Next step", "Nächster Schritt") + "\n" + strings.Join(actions, " ")
	b, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(b)), a
}
