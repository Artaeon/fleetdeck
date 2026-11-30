package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"regexp"
	"strconv"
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
	f, err := os.Open(path)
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
	if p.Language == "de" {
		label = map[string]string{"critical": "🔴 KRITISCH", "warning": "🟠 WARNUNG", "recovery": "🟢 WIEDER ERREICHBAR", "info": "🔵 INFO"}[level]
	}
	if label == "" {
		label = "● FleetDeck"
	}
	if level == "recovery" && p.Language == "de" {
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
		if p.Language == "de" {
			format = "02.01.2006 15:04 MST"
		}
		meta += "  ·  " + when.Format(format)
	}
	if a.Incident != "" {
		meta += "  ·  " + boundedTelegram(strings.Join(strings.Fields(a.Incident), " "), 64)
	}
	text := boundedTelegram(header+"\n"+meta+"\n\n"+strings.TrimSpace(a.Message), limit)
	return text, []telegramEntity{{Type: "bold", Length: len(utf16.Encode([]rune(header)))}}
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
func (p *TelegramProvider) SendDocument(alert Alert, pdf []byte, filename string) (int64, error) {
	if err := ValidateReportPDF(pdf); err != nil {
		return 0, err
	}
	if !reportFilename.MatchString(filename) {
		return 0, fmt.Errorf("invalid calendar PDF filename")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	caption, entities := p.card(alert, 1024)
	styles, _ := json.Marshal(entities)
	fields := map[string]string{"chat_id": strconv.FormatInt(p.ChatID, 10), "caption": caption, "caption_entities": string(styles), "protect_content": "true"}
	if p.ThreadID != 0 {
		fields["message_thread_id"] = strconv.FormatInt(p.ThreadID, 10)
	}
	for key, value := range fields {
		if err := w.WriteField(key, value); err != nil {
			return 0, err
		}
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "document", "filename": filename}))
	header.Set("Content-Type", "application/pdf")
	part, err := w.CreatePart(header)
	if err != nil {
		return 0, err
	}
	if _, err = part.Write(pdf); err != nil {
		return 0, err
	}
	if err = w.Close(); err != nil {
		return 0, err
	}
	var msg struct {
		ID   int64 `json:"message_id"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Thread int64 `json:"message_thread_id"`
	}
	err = p.telegramAPI(context.Background(), "sendDocument", w.FormDataContentType(), &buf, &msg)
	if err != nil {
		return 0, err
	}
	if msg.ID <= 0 || msg.Chat.ID != p.ChatID || (p.ThreadID != 0 && msg.Thread != p.ThreadID) {
		return 0, fmt.Errorf("unexpected Telegram document receipt")
	}
	return msg.ID, nil
}

var reportFilename = regexp.MustCompile(`^FleetDeck-(daily|weekly|monthly)-[0-9]{4}-[0-9]{2}-[0-9]{2}\.pdf$`)

func (p *TelegramProvider) PinMessage(id int64) error {
	if id <= 0 {
		return fmt.Errorf("invalid Telegram message ID")
	}
	var ok bool
	if err := p.telegramJSON(context.Background(), "pinChatMessage", map[string]any{"chat_id": p.ChatID, "message_id": id, "disable_notification": true}, &ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telegram did not confirm the pin")
	}
	return nil
}
