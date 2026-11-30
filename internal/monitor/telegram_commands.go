package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
	"github.com/fleetdeck/fleetdeck/internal/deploy"
)

type telegramUpdate struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Text string `json:"text"`
		Date int64  `json:"date"`
		From struct {
			ID  int64 `json:"id"`
			Bot *bool `json:"is_bot"`
		} `json:"from"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		Forward    json.RawMessage `json:"forward_origin"`
		SenderChat json.RawMessage `json:"sender_chat"`
		ViaBot     json.RawMessage `json:"via_bot"`
		Business   string          `json:"business_connection_id"`
	} `json:"message"`
}
type telegramCursor struct {
	LastStatusReply  time.Time `json:"last_status_reply,omitzero"`
	LastReportsReply time.Time `json:"last_reports_reply,omitzero"`
	Destination      string    `json:"destination"`
	Offset           int64     `json:"offset"`
	Seen             time.Time `json:"last_update"`
	LastReply        time.Time `json:"last_reply"`
}

func (p *TelegramProvider) commandText(command, dir, dest string, now time.Time) string {
	de := p.Language == "de"
	tr := func(en, german string) string {
		if de {
			return german
		}
		return en
	}
	if command == "/hilfe" || command == "/help" || command == "/start" {
		return tr("FleetDeck · Read-only queries\n/status  Latest security counts\n/reports  Report delivery and pins", "FleetDeck · Lesezugriff\n/status  Letzter Sicherheitsstand\n/berichte  Berichtszustellung und Pins")
	}
	var latest *TelegramCounts
	var rows []string
	loc := time.UTC
	if p.Timezone != "" {
		if z, err := time.LoadLocation(p.Timezone); err == nil {
			loc = z
		}
	}
	stamp := func(t time.Time) string { return t.In(loc).Format("02.01.2006 15:04 MST") }
	for _, edition := range []string{"daily", "weekly", "monthly"} {
		v, err := readTelegramView(dir, edition, dest, now)
		label := map[string]string{"daily": tr("Daily", "Täglich"), "weekly": tr("Weekly", "Wöchentlich"), "monthly": tr("Monthly", "Monatlich")}[edition]
		line := tr("No published status", "Kein veröffentlichter Stand")
		if err == nil {
			line = tr("No confirmed pin yet", "Bisher kein bestätigter Pin")
			if !v.Pinned.IsZero() {
				line = tr("Pinned ", "Angepinnt ") + stamp(v.Pinned)
				if v.Counts != nil && v.Counts.FirstDay != "" {
					window := v.Counts.FirstDay
					if window != v.Counts.LastDay {
						window += " – " + v.Counts.LastDay
					}
					line = window + "\n" + line
				}
			}
			if v.AwaitingPin {
				line += tr(" · PDF delivered, pin pending", " · PDF zugestellt, Pin ausstehend")
			} else if v.Pending {
				line += tr(" · delivery pending", " · Zustellung ausstehend")
			}
			if now.Sub(v.Evaluated) > 2*time.Hour {
				line += tr(" · evaluation overdue", " · Auswertung überfällig")
			}
			if v.Counts != nil && (latest == nil || v.Counts.AsOf.After(latest.AsOf)) {
				latest = v.Counts
			}
		}
		rows = append(rows, label+"\n"+line)
	}
	if command != "/status" {
		return tr("FleetDeck · Report delivery", "FleetDeck · Berichtszustellung") + "\n\n" + strings.Join(rows, "\n\n")
	}
	if latest == nil {
		return tr("FleetDeck · No confirmed security snapshot available.", "FleetDeck · Kein bestätigter Sicherheitsstand verfügbar.")
	}
	age := ""
	if now.Sub(latest.AsOf) > 26*time.Hour {
		age = tr(" · stale", " · veraltet")
	}
	counts := fmt.Sprintf(tr("Current scans %d/%d\nCritical %d · Findings/updates %d · Incomplete %d", "Aktuelle Scans %d/%d\nKritisch %d · Hinweise/Updates %d · Ungeklärt %d"), latest.Scanned, latest.Hosts, latest.Critical, latest.Warnings, latest.Unknown)
	if latest.Scanned == 0 {
		counts = fmt.Sprintf(tr("Current scans 0/%d\nScan findings unavailable · Incomplete %d", "Aktuelle Scans 0/%d\nScanbefunde offen · Ungeklärt %d"), latest.Hosts, latest.Unknown)
	}
	switch {
	case age != "":
		counts += "\n\n" + tr("Check the report timer and the age of its scan inputs.", "Berichtstimer und Alter der Scanquellen prüfen.")
	case latest.Critical > 0:
		counts += "\n\n" + tr("Open the pinned PDF for the affected hosts and priority actions.", "Betroffene Hosts und priorisierte Schritte stehen im angepinnten PDF.")
	case latest.Scanned < latest.Hosts || latest.Unknown > 0:
		counts += "\n\n" + tr("Review missing scans and controls in the pinned PDF.", "Fehlende Scans und offene Kontrollen im angepinnten PDF prüfen.")
	}
	return tr("FleetDeck · Latest confirmed report", "FleetDeck · Letzter bestätigter Bericht") + "\n" + stamp(latest.AsOf) + age + "\n\n" + counts
}

func (u telegramUpdate) command(reader int64, now time.Time) string {
	m := u.Message
	if m == nil || m.Chat.Type != "private" || m.From.Bot == nil || *m.From.Bot ||
		m.From.ID != reader || m.Chat.ID != reader ||
		m.Forward != nil || m.ViaBot != nil || m.SenderChat != nil || m.Business != "" ||
		m.Date < now.Add(-2*time.Minute).Unix() || m.Date > now.Add(30*time.Second).Unix() {
		return ""
	}
	switch m.Text {
	case "/start", "/help", "/hilfe", "/status", "/reports", "/berichte":
		return m.Text
	}
	return ""
}

func (p *TelegramProvider) pollCommands(ctx context.Context, reader int64, dir, path string, cur *telegramCursor) error {
	// After a week of inactivity Telegram may restart with a lower update ID.
	offset := cur.Offset
	if !cur.Seen.IsZero() && time.Since(cur.Seen) > 6*24*time.Hour {
		offset = 0
	}
	var updates []telegramUpdate
	if err := p.telegramJSON(ctx, "getUpdates", map[string]any{"offset": offset, "limit": 8, "timeout": 15, "allowed_updates": []string{"message"}}, &updates); err != nil {
		return err
	}
	for _, u := range updates {
		if u.ID <= 0 || u.ID < offset || u.ID >= 1<<52 {
			continue
		}
		now := time.Now().UTC()
		command := u.command(reader, now)
		reply := command != "" && (cur.LastReply.IsZero() || now.Sub(cur.LastReply) >= 3*time.Second)
		cur.Seen = now
		cur.Offset = u.ID + 1
		offset = cur.Offset
		if reply {
			cur.LastReply = now
		}
		// Checkpoint before replying. Repeated delivery cannot cause a reply storm.
		if err := deliverystate.Write(path, cur, 4096); err != nil {
			return err
		}
		if reply {
			if err := p.sendText(ctx, p.commandText(command, dir, cur.Destination, now), nil); err != nil {
				return err
			}
			// These receipts let the operator check the two live queries without logging chat contents.
			switch command {
			case "/status":
				cur.LastStatusReply = time.Now().UTC()
			case "/berichte", "/reports":
				cur.LastReportsReply = time.Now().UTC()
			default:
				continue
			}
			if err := deliverystate.Write(path, cur, 4096); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *TelegramProvider) ListenReadOnly(ctx context.Context, reader int64, dir, path string) error {
	if err := p.validate(); err != nil {
		return err
	}
	if reader <= 0 || p.ChatID != reader || p.ThreadID != 0 || !filepath.IsAbs(dir) || !filepath.IsAbs(path) {
		return errors.New("commands require an explicitly enrolled private user/chat and absolute summary and state paths")
	}
	if err := deliverystate.PrivateDir(path); err != nil {
		return err
	}
	lock, err := deploy.AcquireLock(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer lock.Release()
	dest, err := providerDestination(p)
	if err != nil {
		return err
	}
	cur := telegramCursor{Destination: dest}
	if err := deliverystate.Read(path, &cur, 4096); err != nil && !os.IsNotExist(err) {
		return err
	}
	if cur.Destination != dest || cur.Offset < 0 || cur.Offset > 1<<52 || (cur.Offset > 0 && cur.Seen.IsZero()) {
		return errors.New("invalid or differently enrolled Telegram command state")
	}
	for ctx.Err() == nil {
		if err := p.pollCommands(ctx, reader, dir, path, &cur); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
	return nil
}
