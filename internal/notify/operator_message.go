package notify

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Write only fixed labels, counts and trusted timestamps. Journal text, account names, addresses,
// fingerprints and free-form audit details never enter a notification.
func operatorMessage(p *AccessPolicy, counts, roles, methods map[string]int, first, last time.Time) (string, string, string) {
	de := p.Language == "de"
	tr := func(en, deText string) string {
		if de {
			return deText
		}
		return en
	}
	level := "info"
	title := tr("Server activity", "Aktivität auf dem Server")
	next := tr("See the private FleetDeck log for details.", "Details stehen im privaten FleetDeck-Protokoll.")
	failed := 0
	for k, n := range counts {
		if strings.HasSuffix(k, ".failed") {
			failed += n
		}
	}
	unknown := roles["unassigned"] + roles["unknown"]
	denied := counts["ssh.authentication.rejected"]
	switch {
	case roles["root"] > 0:
		level = "critical"
		title = tr("Direct root SSH login", "Direkte SSH-Anmeldung als root")
		next = tr("Verify the session from an independent console. If unexpected, preserve logs and revoke compromised access.", "Sitzung über eine unabhängige Konsole prüfen. Bei unbekanntem Zugriff Protokolle sichern und betroffene Zugänge sperren.")
	case counts["fleetdeck.backup.restore.failed"] > 0:
		level = "critical"
		title = tr("Restore failed", "Wiederherstellung fehlgeschlagen")
		next = tr("Keep writes paused and preserve the failure log. Verify the last tested copy in isolation before restoring traffic.", "Schreibzugriffe pausiert lassen und das Fehlerprotokoll sichern. Die letzte erfolgreich getestete Kopie in einer isolierten Umgebung prüfen.")
	case counts["fleetdeck.backup.push.auto.failed"]+counts["fleetdeck.backup.push.failed"] > 0:
		level = "warning"
		title = tr("Offsite copy unconfirmed", "Externe Sicherung nicht bestätigt")
		next = tr("Keep the local copy. Check remote capacity and credentials, retry and verify the remote bytes.", "Lokale Kopie behalten. Speicherplatz und Zugang am Sicherungsziel prüfen, Übertragung wiederholen und Daten zurücklesen.")
	case counts["fleetdeck.backup.create.failed"] > 0:
		level = "warning"
		title = tr("A backup failed", "Sicherung fehlgeschlagen")
		next = tr("Check the last successful backup and the next retry.", "Letzte erfolgreiche Sicherung und nächsten Wiederholungsversuch prüfen.")
	case roles["password"] > 0:
		level = "warning"
		title = tr("SSH password login accepted", "SSH-Anmeldung mit Passwort")
		next = tr("Verify the account and its effective authentication rules now.", "Konto und wirksame SSH-Regeln jetzt prüfen.")
	case roles["changed"] > 0:
		level = "warning"
		title = tr("Known service key from a different source", "Bekannter Dienstschlüssel von anderer Quelle")
		next = tr("Verify the source independently before changing the profile.", "Die Herkunft unabhängig prüfen, bevor das Zugangsprofil geändert wird.")
	case unknown > 0:
		level = "warning"
		title = tr("SSH login needs identification", "SSH-Anmeldung zuordnen")
		next = tr("A login succeeded. Compare the time with planned work. Check the account, source and key in the private SSH log.", "Die Anmeldung war erfolgreich. War zu dieser Zeit ein Zugriff geplant? Prüfe Konto, Herkunft und Schlüssel im privaten SSH-Protokoll.")
	case counts["fleetdeck.operator.denied.failed"]+counts["fleetdeck.auth.login.failed"] > 0:
		level = "warning"
		title = tr("Dashboard access denied", "Zugriff auf das Portal abgewiesen")
		next = tr("Review recent sign-ins and the private device assignments. Revoke a lost device immediately.", "Letzte Anmeldungen und die private Gerätezuordnung prüfen. Ein verlorenes Gerät sofort sperren.")
	case failed > 0:
		level = "warning"
		title = tr("A server operation failed", "Serveraktion fehlgeschlagen")
	case roles["interactive"] > 0 && methods["pam"] > 0:
		level = "warning"
		title = tr("Interactive SSH login needs verification", "Interaktive SSH-Anmeldung prüfen")
		next = tr("The log confirms the interactive step. Verify the login time and required factors privately.", "Die interaktive Anmeldung war erfolgreich. Den ersten Faktor kann das Protokoll nicht belegen. Zeitpunkt und vorgeschriebene Anmeldeschritte privat prüfen.")
	case denied > 0:
		level = "warning"
		title = tr("SSH attempts rejected", "SSH-Versuche abgewiesen")
		next = tr("Check recurring sources and the SSH protection in the private log.", "Bei Wiederholungen die Quellen und den SSH-Schutz im privaten Protokoll prüfen.")
	case roles["interactive"] > 0 && methods["chain"] == counts["ssh.login.accepted"]:
		title = tr("SSH login · two steps confirmed", "SSH-Anmeldung · zwei Schritte bestätigt")
		next = tr("The log links the key and interactive step to the same connection. Confirm this was planned.", "Schlüssel und interaktive Abfrage gehören laut Protokoll zur selben Verbindung. Bitte mit den geplanten Anmeldungen abgleichen.")
	case roles["interactive"] > 0:
		title = tr("Interactive SSH login accepted", "Interaktive SSH-Anmeldung bestätigt")
		next = tr("Check whether an operator planned this login.", "Mit dem vorgesehenen Administratorzugriff abgleichen.")
	case counts["fleetdeck.auth.login.succeeded"] > 0:
		title = tr("Dashboard sign-in accepted", "Anmeldung am Portal erfolgreich")
		next = tr("Check the time against planned access. If unexpected, revoke the session and review recent changes.", "Uhrzeit mit geplanten Zugriffen abgleichen. Bei unbekannter Anmeldung die Sitzung sperren und letzte Änderungen prüfen.")
	case roles["monitoring"] > 0 && roles["backup"] == 0:
		title = tr("Monitoring tunnel connected", "Überwachung verbunden")
		next = tr("Account, key and source match the configured monitoring profile. This is expected when a tunnel reconnects.", "Konto, Schlüssel und Herkunft passen zum hinterlegten Überwachungszugang. Beim Wiederverbinden des Tunnels ist das zu erwarten.")
	case roles["backup"] > 0 && roles["monitoring"] == 0:
		title = tr("Backup connection established", "Sicherungszugang verbunden")
		next = tr("Account, key and source match the backup profile. The backup job reports its own outcome.", "Konto, Schlüssel und Herkunft passen zum Sicherungszugang. Ob die Sicherung gelungen ist, meldet der Sicherungsauftrag separat.")
	case counts["fleetdeck.backup.restore.succeeded"] > 0:
		title = tr("Restore completed", "Wiederherstellung abgeschlossen")
	case counts["fleetdeck.backup.create.succeeded"] > 0:
		title = tr("Backup completed", "Sicherung abgeschlossen")
	}
	if counts["ssh.login.accepted"] > 0 && denied > 0 {
		if level == "info" {
			level = "warning"
		}
		if roles["root"] == 0 && level != "critical" && failed == 0 {
			title = tr("Successful and rejected SSH access", "SSH-Zugriffe zugelassen und abgewiesen")
		}
		next += tr(" Check successful sessions separately. The rejected events may be unrelated.", " Erfolgreiche Sitzungen separat prüfen. Die abgewiesenen Versuche können unabhängig davon sein.")
	}
	if roles["changed"]+roles["password"]+unknown > 0 {
		next += tr(" If unrecognized, use independent console access to preserve evidence and contain the affected account.", " Wenn du den Zugriff nicht zuordnen kannst, sichere die Protokolle über die Serverkonsole und sperre den betroffenen Zugang.")
	}
	if counts["fleetdeck.backup.restore.failed"] > 0 && roles["root"] > 0 {
		next += tr(" Also check the failed restore.", " Auch die fehlgeschlagene Wiederherstellung prüfen.")
	}
	var lines []string
	if !first.IsZero() {
		stamp := func(t time.Time) string {
			if de {
				return t.In(p.location).Format("02.01.2006 15:04:05 MST")
			}
			return t.In(p.location).Format(time.RFC3339)
		}
		observed := stamp(first)
		if !last.Equal(first) {
			observed += " – " + stamp(last)
		}
		lines = append(lines, observed)
	}
	add := func(n int, en, deText string) {
		if n > 0 {
			lines = append(lines, fmt.Sprintf("%d × %s", n, tr(en, deText)))
		}
	}
	add(counts["ssh.login.accepted"], "Successful SSH login", "Erfolgreiche SSH-Anmeldung")
	add(roles["root"], "Direct root login", "Direkte Anmeldung als root")
	add(roles["monitoring"], "Known monitoring access", "Bekannter Überwachungszugang")
	add(roles["backup"], "Known backup access", "Bekannter Sicherungszugang")
	add(roles["changed"], "Known service key, different source", "Dienstschlüssel mit abweichender Herkunft")
	add(roles["password"], "Password login accepted", "Passwortanmeldung akzeptiert")
	add(roles["interactive"], "Interactive login accepted", "Interaktive Anmeldung akzeptiert")
	add(unknown, "Access without a matching service profile", "Zugang ohne passendes Dienstprofil")
	add(denied, "Rejected SSH event", "Abgewiesenes SSH-Ereignis")
	add(methods["key"], "Public key accepted", "SSH-Schlüssel akzeptiert")
	add(methods["other"], "Authentication method unclear", "Anmeldeverfahren ungeklärt")
	if methods["chain"] > 0 {
		add(methods["chain"], "Key and interactive step documented", "Schlüssel und interaktiver Schritt belegt")
	}
	if methods["pam"] > 0 {
		add(methods["pam"], "Interactive step documented, previous step unconfirmed", "Interaktiver Schritt belegt, erster Faktor unbelegt")
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		if strings.HasPrefix(k, "fleetdeck.") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {

		name := operationLabels[k]
		if name[0] == "" {
			if strings.HasSuffix(k, ".failed") {
				name = [2]string{"FleetDeck operation failed", "FleetDeck-Vorgang fehlgeschlagen"}
			} else {
				name = [2]string{"FleetDeck operation completed", "FleetDeck-Vorgang abgeschlossen"}
			}
		}
		add(counts[k], name[0], name[1])
	}
	heading := tr("Next step", "Nächster Schritt")
	if len(counts) == 1 && level == "info" && roles["monitoring"]+roles["backup"] > 0 && roles["interactive"] == 0 {
		heading = tr("Why this is expected", "Warum das zu erwarten ist")
	}
	return title, level, heading + "\n" + next + "\n\n" + tr("Observed", "Beobachtet") + "\n" + strings.Join(lines, "\n")
}

var operationLabels = map[string][2]string{
	"fleetdeck.backup.push.auto.failed":    {"Automatic offsite copy failed", "Automatische externe Sicherung fehlgeschlagen"},
	"fleetdeck.backup.push.failed":         {"Offsite copy failed", "Externe Sicherung fehlgeschlagen"},
	"fleetdeck.backup.push.auto.succeeded": {"Automatic remote comparison passed", "Automatischer externer Abgleich erfolgreich"},
	"fleetdeck.backup.push.succeeded":      {"Remote comparison passed", "Externer Abgleich erfolgreich"},
	"fleetdeck.auth.login.succeeded":       {"Dashboard sign-in accepted", "Anmeldung am Portal erfolgreich"},
	"fleetdeck.auth.login.failed":          {"Dashboard sign-in rejected", "Anmeldung am Portal abgewiesen"},
	"fleetdeck.operator.denied.failed":     {"Personal device access denied", "Persönlicher Gerätezugriff abgewiesen"},
	"fleetdeck.operator.request.succeeded": {"Authenticated change request accepted", "Angemeldete Änderung angenommen"},
	"fleetdeck.operator.request.failed":    {"Authenticated change request failed", "Angemeldete Änderung fehlgeschlagen"},
	"fleetdeck.backup.restore.failed":      {"Restore failed", "Wiederherstellung fehlgeschlagen"},
	"fleetdeck.backup.restore.succeeded":   {"Restore completed", "Wiederherstellung abgeschlossen"},
	"fleetdeck.backup.create.failed":       {"Backup failed", "Sicherung fehlgeschlagen"},
	"fleetdeck.backup.create.succeeded":    {"Backup completed", "Sicherung abgeschlossen"},
}
