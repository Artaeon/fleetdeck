package securityreport

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/fleetdeck/fleetdeck/internal/securitywatch"
)

type telegramDocumentChannel struct {
	testProvider
	documents, pins int
	refusePin       bool
	filename        string
}

func (p *telegramDocumentChannel) SendDocument(a monitor.Alert, pdf []byte, filename string) (int64, error) {
	p.documents++
	p.filename = filename
	return 73, monitor.ValidateReportPDF(pdf)
}
func (p *telegramDocumentChannel) PinMessage(id int64) error {
	p.pins++
	if p.refusePin || id != 73 {
		return errors.New("pin refused")
	}
	return nil
}

func TestTelegramCalendarPinReceiptSurvivesRetries(t *testing.T) {
	for _, edition := range []string{"daily", "weekly", "monthly"} {
		t.Run(edition, func(t *testing.T) {
			s := calendar(t, edition)
			s.TelegramPDF = true
			s.TelegramViewDir = filepath.Dir(privateState(t))
			state := privateState(t)
			at := time.Date(2026, 6, 1, 8, 0, 0, 0, s.Location)
			r := Report{GeneratedAt: at, Nodes: []Node{{Label: "private-node", Status: "checked", evidence: "private"}}}
			bot := &telegramDocumentChannel{testProvider: testProvider{name: "telegram"}, refusePin: true}
			deliver := func() error { return DeliverBriefing(state, r, "de", s, []monitor.AlertProvider{bot}) }
			view := func() monitor.TelegramView {
				t.Helper()
				raw, err := os.ReadFile(filepath.Join(s.TelegramViewDir, edition+".json"))
				if err != nil || strings.Contains(string(raw), "private") {
					t.Fatal("projection", err, string(raw))
				}
				var v monitor.TelegramView
				if err = json.Unmarshal(raw, &v); err != nil || !v.Valid() {
					t.Fatal(err, v)
				}
				return v
			}
			if err := deliver(); err == nil || bot.documents != 1 || bot.pins != 1 || bot.filename != "FleetDeck-"+edition+"-2026-06-01.pdf" {
				t.Fatal("first attempt", err, bot)
			}
			if v := view(); !v.Pending || !v.AwaitingPin || v.Counts != nil {
				t.Fatal(v)
			}
			queued, err := readState(state)
			if err != nil || queued.Pending["telegram"].TelegramMessageID != 73 {
				t.Fatal(err)
			}
			bot.recipient = "different"
			bot.refusePin = false
			if err := deliver(); err == nil || bot.pins != 1 {
				t.Fatal("redirected pending pin")
			}
			bot.recipient = ""
			r.GeneratedAt = r.GeneratedAt.Add(time.Hour)
			r.Nodes[0].Critical = 17
			if err := deliver(); err != nil || bot.documents != 1 || bot.pins != 2 {
				t.Fatal("retry", err, bot)
			}
			if v := view(); v.Pending || v.Counts.Critical != 0 || !v.Counts.AsOf.Equal(at) || !v.Pinned.Equal(r.GeneratedAt) {
				t.Fatal(v)
			}
			if err := deliver(); err != nil || bot.documents != 1 || bot.pins != 2 {
				t.Fatal("duplicate", err, bot)
			}
			if edition == "daily" {
				r.GeneratedAt = r.GeneratedAt.AddDate(0, 0, 1)
				r.Nodes[0].Critical = 0
				if err := deliver(); err != nil || bot.documents != 2 {
					t.Fatal("quiet day omitted", err)
				}
			}
		})
	}
}

func TestMonthlyEvidenceUsesCompletedLocalCalendarMonth(t *testing.T) {
	s := calendar(t, "monthly")
	for _, tc := range []struct {
		issue string
		days  int
	}{{"2024-03-01", 29}, {"2025-03-01", 28}, {"2025-04-01", 31}, {"2025-05-01", 30}, {"2026-01-01", 31}} {
		date, err := time.ParseInLocation(time.DateOnly, tc.issue, s.Location)
		if err != nil {
			t.Fatal(err)
		}
		r := Report{GeneratedAt: date.Add(8 * time.Hour), Nodes: []Node{{Label: "node-a", Status: "unknown", Unknown: 1}}}
		p := r.period(s)
		if len(p.days) != tc.days || !p.end.Equal(date) || p.first.Day() != 1 || p.days[tc.days-1].date.Day() != tc.days || p.days[0].observed != 0 {
			t.Fatal(tc, p)
		}
		pdf, err := r.CalendarPDF(s, "de")
		if err != nil || monitor.ValidateReportPDF(pdf) != nil {
			t.Fatal(err)
		}
	}
}

func TestCalendarCoverageAndLongestMissingRun(t *testing.T) {
	s := calendar(t, "weekly")
	at := time.Date(2025, 3, 31, 9, 0, 0, 0, s.Location)
	node := func(label string, dates ...int) Node {
		n := Node{Label: label}
		for _, day := range dates {
			n.history = append(n.history, securitywatch.Observation{CheckedAt: time.Date(2025, 3, day, 16, 0, 0, 0, s.Location)})
		}
		return n
	}
	r := Report{GeneratedAt: at, Nodes: []Node{node("node-a", 24, 27, 30), node("node-b", 24, 30)}}
	review := r.Week(s)
	if review.Coverage != (DayCoverage{Full: 2, Partial: 1, Missing: 4}) || review.LongestGaps["node-a"] != (ObservationGap{"2025-03-25", "2025-03-26", 2}) || review.LongestGaps["node-b"].Days != 5 {
		t.Fatal(review)
	}
	s.TelegramPDF = true
	if msg := r.briefingText(s, "de", nil); !strings.Contains(msg, "2 vollständig erfasst") || !strings.Contains(msg, "4 ohne Messung") {
		t.Fatal(msg)
	}
}
