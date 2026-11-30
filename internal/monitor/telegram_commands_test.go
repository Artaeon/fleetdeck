package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func telegramResult(result string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + "}")), Header: make(http.Header)}
}

func TestTelegramDocumentAndPinContract(t *testing.T) {
	p := &TelegramProvider{BotToken: testTelegramToken, ChatID: -234, ThreadID: 4, Language: "de", Timezone: "Europe/Vienna"}
	correct := true
	pdf := "%PDF-1.4\nfixture\n%%EOF"
	p.client = &http.Client{Transport: telegramTransport(func(r *http.Request) (*http.Response, error) {
		switch path.Base(r.URL.Path) {
		case "sendDocument":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			f, h, err := r.FormFile("document")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			body, err := io.ReadAll(f)
			if err != nil || h.Filename != "FleetDeck-monthly-2026-11-01.pdf" || h.Header.Get("Content-Type") != "application/pdf" || string(body) != pdf {
				t.Fatal("attachment", h, err)
			}
			caption := r.FormValue("caption")
			var entities []telegramEntity
			if json.Unmarshal([]byte(r.FormValue("caption_entities")), &entities) != nil || len(entities) != 1 || entities[0].Length != len(utf16.Encode([]rune(strings.SplitN(caption, "\n", 2)[0]))) || len(utf16.Encode([]rune(caption))) > 1024 || !strings.Contains(caption, "<Monatsbericht>") || r.FormValue("parse_mode") != "" || r.FormValue("protect_content") != "true" || r.FormValue("chat_id") != "-234" || r.FormValue("message_thread_id") != "4" {
				t.Fatal("incorrect document card")
			}
			chat := -234
			if !correct {
				chat = -999
			}
			return telegramResult(fmt.Sprintf(`{"message_id":23,"chat":{"id":%d},"message_thread_id":4}`, chat)), nil
		case "pinChatMessage":
			var data map[string]any
			if json.NewDecoder(r.Body).Decode(&data) != nil || data["disable_notification"] != true || data["message_id"] != float64(23) || data["chat_id"] != float64(-234) {
				t.Fatal(data)
			}
			return telegramResult("true"), nil
		}
		t.Fatal("unexpected method")
		return nil, nil
	})}
	alert := Alert{Level: "warning", Title: "<Monatsbericht>", Message: strings.Repeat("🔒", 600), Timestamp: time.Now()}
	send := func() (int64, error) { return p.SendDocument(alert, []byte(pdf), "FleetDeck-monthly-2026-11-01.pdf") }
	id, err := send()
	if err != nil || id != 23 {
		t.Fatal(err, id)
	}
	if err = p.PinMessage(id); err != nil {
		t.Fatal(err)
	}
	correct = false
	if _, err = send(); err == nil {
		t.Fatal("accepted another chat's receipt")
	}
}

func TestTelegramCommandRequiresEnrolledDirectHumanMessage(t *testing.T) {
	now := time.Now()
	for _, tc := range []string{"valid", "wrong user", "wrong chat", "group", "bot", "unknown sender", "forward", "sender chat", "via bot", "business", "edited", "old", "future", "args", "mutating"} {
		body := map[string]any{"chat": map[string]any{"type": "private", "id": 123}, "from": map[string]any{"is_bot": false, "id": 123}, "date": now.Unix(), "text": "/status"}
		key := "message"
		switch tc {
		case "wrong user":
			body["from"].(map[string]any)["id"] = 124
		case "wrong chat":
			body["chat"].(map[string]any)["id"] = 124
		case "group":
			body["chat"].(map[string]any)["type"] = "group"
		case "bot":
			body["from"].(map[string]any)["is_bot"] = true
		case "unknown sender":
			delete(body["from"].(map[string]any), "is_bot")
		case "forward":
			body["forward_origin"] = map[string]any{}
		case "sender chat":
			body["sender_chat"] = map[string]any{}
		case "via bot":
			body["via_bot"] = map[string]any{}
		case "business":
			body["business_connection_id"] = "business"
		case "edited":
			key = "edited_message"
		case "old":
			body["date"] = now.Add(-3 * time.Minute).Unix()
		case "future":
			body["date"] = now.Add(time.Minute).Unix()
		case "args":
			body["text"] = "/status node-a"
		case "mutating":
			body["text"] = "/restart"
		}
		b, _ := json.Marshal(map[string]any{key: body})
		var update telegramUpdate
		if err := json.Unmarshal(b, &update); err != nil || (update.command(123, now) != "") != (tc == "valid") {
			t.Fatal(tc, err)
		}
	}
}

func TestTelegramPollAcknowledgesBeforeReplyAndHidesOtherDestination(t *testing.T) {
	now := time.Now().UTC()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "cursor")
	p := &TelegramProvider{BotToken: testTelegramToken, ChatID: 123, Language: "de"}
	dest, err := providerDestination(p)
	if err != nil {
		t.Fatal(err)
	}
	view := TelegramView{Edition: "daily", Destination: dest, Evaluated: now, Pinned: now, Counts: &TelegramCounts{FirstDay: "2025-03-24", LastDay: "2025-03-24", AsOf: now, Hosts: 2, Scanned: 1, Unknown: 1}}
	if err := PublishTelegramView(dir, view); err != nil {
		t.Fatal(err)
	}
	if s := p.commandText("/status", dir, strings.Repeat("a", 64), now); strings.Contains(s, "1/2") {
		t.Fatal("cross-destination snapshot")
	}
	if s := p.commandText("/berichte", dir, dest, now.Add(3*time.Hour)); !strings.Contains(s, "überfällig") || !strings.Contains(s, "Angepinnt") || !strings.Contains(s, "2025-03-24") {
		t.Fatal(s)
	}
	if s := p.commandText("/status", dir, dest, now.Add(27*time.Hour)); !strings.Contains(s, "veraltet") {
		t.Fatal(s)
	}
	cur := telegramCursor{Destination: dest}
	replies := 0
	p.client = &http.Client{Transport: telegramTransport(func(r *http.Request) (*http.Response, error) {
		if path.Base(r.URL.Path) == "getUpdates" {
			message := fmt.Sprintf(`{"from":{"id":123,"is_bot":false},"chat":{"id":123,"type":"private"},"text":"/status","date":%d}`, now.Unix())
			return telegramResult(`[{"update_id":71,"message":` + message + `},{"update_id":72,"message":` + message + `}]`), nil
		}
		var checkpoint telegramCursor
		raw, err := os.ReadFile(state)
		var reply map[string]any
		if err != nil || json.Unmarshal(raw, &checkpoint) != nil || checkpoint.Offset != 72 || json.NewDecoder(r.Body).Decode(&reply) != nil || reply["chat_id"] != float64(123) || !strings.Contains(reply["text"].(string), "Aktuelle Scans 1/2") {
			t.Fatal("reply or checkpoint invalid", err)
		}
		replies++
		return telegramResult("true"), nil
	})}
	for i := 0; i < 2; i++ {
		if err := p.pollCommands(context.Background(), 123, dir, state, &cur); err != nil {
			t.Fatal(err)
		}
	}
	if replies != 1 || cur.Offset != 73 || cur.LastStatusReply.IsZero() || !cur.LastReportsReply.IsZero() {
		t.Fatal(replies, cur)
	}
}
