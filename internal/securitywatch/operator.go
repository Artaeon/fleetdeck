package securitywatch

import (
	"fmt"
	"strings"
)

// Only fixed phrases and counts leave the server. Count each advisory once at
// its highest observed severity, even when several running images contain it.
func operatorSummary(r Report, lang string) (string, string) {
	tr := func(en, de string) string {
		if lang == "de" {
			return de
		}
		return en
	}
	crit, warn, unknown := r.Counts()
	title := tr("Security review", "Sicherheitsprüfung")
	if crit+warn+unknown == 0 {
		return tr("Previous security findings cleared", "Bisherige Sicherheitsmeldungen erledigt"), tr("The completed checks have no outstanding findings.", "Die abgeschlossenen Prüfungen melden keine offenen Befunde.")
	}
	totals := noticeTotals(r)
	imageCount, scanned, incomplete, unsupported := 0, 0, 0, 0
	for _, img := range r.Images {
		if img.Status == "checked" {
			scanned++
		} else {
			incomplete++
		}
		if len(img.Findings) > 0 {
			imageCount++
		}
		for _, f := range img.Findings {
			if f.ID == "unsupported_os_release" {
				unsupported++
				continue
			}

		}
	}
	c := totals.Critical
	var lines []string
	if len(r.Images) > 0 {
		lines = append(lines, fmt.Sprintf(tr("Distinct vulnerabilities · %d critical, %d high. Images affected · %d. Scans completed · %d of %d.", "Unterschiedliche Schwachstellen · %d kritisch, %d hoch. Betroffene Images · %d. Geprüft · %d von %d."), c, totals.High, imageCount, scanned, len(r.Images)))
	}
	if unsupported > 0 {
		lines = append(lines, fmt.Sprintf(tr("Images using an unsupported OS · %d", "Images mit abgelaufenem Betriebssystem-Support · %d"), unsupported))
	}
	nRuntime, runtimeCritical := 0, 0
	for _, ct := range r.Containers {
		if len(ct.Findings) > 0 {
			nRuntime++
		}
		for _, f := range ct.Findings {
			if f.Severity == "critical" {
				runtimeCritical++
			}
		}
	}
	if nRuntime > 0 {
		lines = append(lines, fmt.Sprintf(tr("Configuration · %d containers with findings, including %d critical settings.", "Container mit Konfigurationsbefunden · %d. Kritische Einstellungen · %d."), nRuntime, runtimeCritical))
	}
	if r.Host.Status == "update_available" {
		lines = append(lines, fmt.Sprintf(tr("Operating system · %d available package updates.", "Verfügbare Systempaket-Updates · %d."), r.Host.Count))
	} else if r.Host.Status == "unknown" {
		lines = append(lines, tr("Operating system · package status could not be determined.", "Betriebssystem · Paketstand ungeklärt."))
	}
	if r.Host.RebootRequired {
		lines = append(lines, tr("The host requests a restart. Confirm recovery access and schedule a maintenance window.", "Der Server fordert einen Neustart an. Wiederherstellungszugang prüfen und Wartungsfenster einplanen."))
	}
	if r.Release.Status == "update_available" {
		lines = append(lines, tr("FleetDeck · new version or source revision available.", "FleetDeck · neuer Versions- oder Quellstand verfügbar."))
	}
	if r.Release.Status == "unknown" {
		lines = append(lines, tr("FleetDeck · version comparison incomplete. Check the release channel and repository.", "FleetDeck · Versionsvergleich offen. Versionskanal und Quelle prüfen."))
	}
	if r.Inventory.Status == "unknown" {
		lines = append(lines, tr("The list of running containers could not be verified.", "Die Liste der laufenden Container konnte nicht bestätigt werden."))
	}
	if incomplete > 0 {
		lines = append(lines, fmt.Sprintf(tr("%d image scans are incomplete.", "Unvollständige Image-Prüfungen · %d."), incomplete))
	}
	switch {
	case c > 0:
		title = tr("Critical application vulnerabilities", "Kritische Schwachstellen in Anwendungen")
	case runtimeCritical > 0:
		title = tr("Critical runtime configuration", "Kritische Containerkonfiguration")
	case unknown > 0:
		title = tr("Security check incomplete", "Sicherheitsprüfung unvollständig")
	}
	next := tr("Review affected workloads in the private FleetDeck report. This check installs no updates.", "Betroffene Dienste im privaten FleetDeck-Bericht prüfen. Diese Prüfung installiert keine Updates.")
	if c > 0 {
		next = tr("Review affected images and available fixes first. Test the replacement before deployment.", "Zuerst die betroffenen Images und verfügbaren Korrekturen prüfen. Ersatzversionen vor dem Wechsel testen.")
	}
	if unknown > 0 {
		lines = append(lines, tr("An incomplete check does not establish that earlier risks were resolved.", "Bei unvollständiger Prüfung bleibt offen, ob frühere Risiken behoben sind."))
	}
	return title, tr("Next step", "Nächster Schritt") + "\n" + next + "\n\n" + tr("Findings", "Befunde") + "\n" + strings.Join(lines, "\n")
}
