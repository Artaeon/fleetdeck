package monitor

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestAccessibleMailAndTelegramFormatting(t *testing.T) {
	p := EmailProvider{To: []string{"team@example.org"}}
	a := Alert{Title: "Zugriff 🔑", Message: "Nächster Schritt\n<img src=x onerror=alert(1)>\n\nBeobachtet\nEine Anmeldung", Target: "node", Incident: "FD-example", Level: "warning", Timestamp: time.Now()}
	raw, err := p.message(a, &mail.Address{Address: "sender@example.org"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	typ, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || typ != "multipart/alternative" {
		t.Fatal(typ, err)
	}
	parts := multipart.NewReader(m.Body, params["boundary"])
	for _, kind := range []string{"text/plain", "text/html"} {
		part, err := parts.NextPart()
		if err != nil || !strings.HasPrefix(part.Header.Get("Content-Type"), kind) {
			t.Fatal(err)
		}
		data, err := io.ReadAll(part)
		if err != nil || !bytes.Contains(data, []byte(a.Incident)) || !bytes.Contains(data, []byte(a.Title)) {
			t.Fatal("missing content")
		}
		if kind == "text/html" && (bytes.Contains(data, []byte("<img")) || !bytes.Contains(data, []byte("&lt;img"))) {
			t.Fatal("unescaped HTML")
		}
	}
	tg := TelegramProvider{Language: "de"}
	msg, entities := tg.card(a, 4096)
	units := utf16.Encode([]rune(msg))
	if len(entities) != 4 {
		t.Fatal(entities)
	}
	for i, e := range entities {
		if e.Length < 1 || e.Offset+e.Length > len(units) {
			t.Fatal(e)
		}
		if i == 2 && string(utf16.Decode(units[e.Offset:e.Offset+e.Length])) != "Nächster Schritt" {
			t.Fatal("wrong UTF-16 offsets")
		}
	}
	a.Target = "node\r\nBcc: other@example.org"
	if _, err := p.message(a, &mail.Address{Address: "sender@example.org"}, nil); err == nil {
		t.Fatal("header injection")
	}
}
