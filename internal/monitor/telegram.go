package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// TelegramProvider binds alerts, reports and optional read-only queries to one enrolled chat.
type TelegramProvider struct {
	BotToken string `json:"bot_token"`
	ChatID   int64  `json:"chat_id"`
	Language string `json:"language,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	ThreadID int64  `json:"message_thread_id,omitempty"`
	client   *http.Client
}

var telegramToken = regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{20,128}$`)

func (p *TelegramProvider) Name() string { return "telegram" }

func LoadTelegramProvider(path string) (*TelegramProvider, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open private Telegram configuration")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 65536 {
		return nil, fmt.Errorf("Telegram configuration must be a private regular file (0600 or stricter, at most 64 KiB)")
	}
	var p TelegramProvider
	decoder := json.NewDecoder(io.LimitReader(f, 65537))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid Telegram configuration JSON")
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *TelegramProvider) validate() error {
	if !telegramToken.MatchString(p.BotToken) || p.ChatID == 0 || p.ThreadID < 0 {
		return fmt.Errorf("Telegram requires a bot token, nonzero numeric chat_id and nonnegative message_thread_id")
	}
	if p.Language != "" && p.Language != "en" && p.Language != "de" {
		return fmt.Errorf("unsupported Telegram language")
	}
	if p.Timezone != "" {
		if _, err := time.LoadLocation(p.Timezone); err != nil || p.Timezone == "Local" {
			return fmt.Errorf("invalid Telegram timezone")
		}
	}
	return nil
}

type telegramEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

func boundedTelegram(text string, limit int) string {
	const suffix = "\n[truncated]"
	units := 0
	for i, r := range text {
		units += utf16.RuneLen(r)
		if units > limit {
			prefix := text[:i]
			for units-utf16.RuneLen(r)+len(suffix) > limit && len(prefix) > 0 {
				last, n := utf8.DecodeLastRuneInString(prefix)
				prefix = prefix[:len(prefix)-n]
				units -= utf16.RuneLen(last)
			}
			return prefix + suffix
		}
	}
	return text
}

func (p *TelegramProvider) card(a Alert, limit int) (string, []telegramEntity) {
	level := a.Level
	if level == "info" && a.Incident != "" && a.Target != "" && a.Title == a.Target+" recovered" {
		level = "recovery"
	}
	label := map[string]string{"critical": "🔴 CRITICAL", "warning": "🟠 WARNING", "recovery": "🟢 RECOVERED", "info": "🔵 INFO"}[level]
	lang := p.Language
	if a.Language != "" {
		lang = a.Language
	}
	if lang == "de" {
		label = map[string]string{"critical": "🔴 KRITISCH", "warning": "🟠 WARNUNG", "recovery": "🟢 WIEDER ERREICHBAR", "info": "🔵 INFO"}[level]
	}
	if label == "" {
		label = "● FleetDeck"
	}
	if level == "recovery" && lang == "de" {
		a.Title = a.Target
	}
	title := boundedTelegram(strings.Join(strings.Fields(a.Title), " "), 160)
	if title == "" {
		title = "FleetDeck"
	}
	when := a.Timestamp.UTC()
	if p.Timezone != "" {
		if loc, err := time.LoadLocation(p.Timezone); err == nil {
			when = when.In(loc)
		}
	}
	header := label + "  ·  " + title
	meta := boundedTelegram(strings.Join(strings.Fields(a.Target), " "), 80)
	if !when.IsZero() {
		format := "02 Jan 2006 15:04 MST"
		if lang == "de" {
			format = "02.01.2006 15:04 MST"
		}
		meta += "  ·  " + when.Format(format)
	}
	if a.Incident != "" {
		meta += "  ·  " + boundedTelegram(strings.Join(strings.Fields(a.Incident), " "), 64)
	}
	text := boundedTelegram(header+"\n"+meta+"\n\n"+strings.TrimSpace(a.Message), limit)
	var entities []telegramEntity
	offset := 0
	for i, line := range strings.Split(text, "\n") {
		units := len(utf16.Encode([]rune(line)))
		kind := ""
		if i == 0 {
			kind = "bold"
		} else if i == 1 {
			kind = "italic"
		} else {
			switch line {
			case "Next step", "Nächster Schritt", "Why this is expected", "Warum das zu erwarten ist", "Observed", "Beobachtet", "Findings", "Befunde", "What changed", "Was aufgefallen ist", "Since the previous notification", "Seit der letzten Meldung":
				kind = "bold"
			}
		}
		if kind != "" && units > 0 && len(entities) < 32 {
			entities = append(entities, telegramEntity{Type: kind, Offset: offset, Length: units})
		}
		offset += units + 1
	}
	return text, entities
}

// telegramAPI keeps credential-bearing URLs and private upstream errors out of logs.
func (p *TelegramProvider) telegramAPI(ctx context.Context, method, contentType string, body io.Reader, result any) error {
	if err := p.validate(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+p.BotToken+"/"+method, body)
	if err != nil {
		return fmt.Errorf("invalid Telegram request")
	}
	req.Header.Set("Content-Type", contentType)
	client := p.client
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Telegram request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram request rejected (HTTP %d)", res.StatusCode)
	}
	var reply struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &reply) != nil || !reply.OK {
		return fmt.Errorf("Telegram did not confirm the request")
	}
	if result != nil && json.Unmarshal(reply.Result, result) != nil {
		return fmt.Errorf("invalid Telegram receipt")
	}
	return nil
}
func (p *TelegramProvider) telegramJSON(ctx context.Context, method string, payload, result any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("invalid Telegram payload")
	}
	return p.telegramAPI(ctx, method, "application/json", bytes.NewReader(data), result)
}
func (p *TelegramProvider) Send(a Alert) error {
	text, entities := p.card(a, 4096)
	return p.sendText(context.Background(), text, entities)
}
func (p *TelegramProvider) sendText(ctx context.Context, text string, entities []telegramEntity) error {
	payload := map[string]any{"chat_id": p.ChatID, "text": text, "entities": entities, "protect_content": true, "link_preview_options": map[string]bool{"is_disabled": true}}
	if p.ThreadID != 0 {
		payload["message_thread_id"] = p.ThreadID
	}
	return p.telegramJSON(ctx, "sendMessage", payload, nil)
}

// WriteTelegramPreview renders the exact text and formatting spans offline.
func WriteTelegramPreview(w io.Writer, lang string, a Alert) error {
	p := TelegramProvider{Language: lang}
	text, entities := p.card(a, 4096)
	return json.NewEncoder(w).Encode(map[string]any{"text": text, "entities": entities})
}
