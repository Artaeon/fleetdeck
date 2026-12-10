package monitor

import (
	"fmt"
	"html/template"
	"io"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
	"time"
)

type cardData struct {
	Title, Level, Label, Target, When, Incident string
	Blocks                                      []cardBlock
}
type cardBlock struct{ Heading, Body string }

// All values are plain text. The template has no remote images, tracking,
// scripts or caller-provided links. Even a hostile log string stays text.
var mailCard = template.Must(template.New("alert").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head>
<body style="margin:0;background:#f2f4f7;color:#17212b;font:16px/1.55 -apple-system,BlinkMacSystemFont,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center" style="padding:24px 12px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:560px;background:white;border:1px solid #dfe4eb;border-radius:16px;text-align:left">
<tr><td style="padding:26px 26px 20px;border-bottom:1px solid #e4e9ef">
<div style="color:#465566;font-size:13px;font-weight:600;letter-spacing:1px">FLEETDECK &nbsp; / &nbsp; <span style="color:{{if eq .Level "CRITICAL"}}#ac192d{{else if eq .Level "WARNING"}}#915000{{else}}#145c95{{end}}">{{.Label}}</span></div>
<h1 style="font-size:24px;line-height:1.26;letter-spacing:-.4px;margin:12px 0 8px">{{.Title}}</h1>
<div style="font-size:14px;color:#465566">{{.Target}} &nbsp;·&nbsp; {{.When}}</div></td></tr>
<tr><td style="padding:4px 26px 24px">{{range .Blocks}}
{{if .Heading}}<h2 style="font-size:16px;margin:20px 0 4px">{{.Heading}}</h2>{{end}}
<div style="white-space:pre-wrap;overflow-wrap:anywhere;margin-top:8px">{{.Body}}</div>{{end}}</td></tr>
{{if .Incident}}<tr><td style="padding:15px 26px;color:#465566;border-top:1px solid #e4e9ef;font:13px monospace">{{.Incident}}</td></tr>{{end}}
</table></td></tr></table></body></html>`))

func mailLevel(a Alert) string {
	if a.Language == "de" {
		switch a.Level {
		case "critical":
			return "KRITISCH"
		case "warning":
			return "WARNUNG"
		}
	}
	return strings.ToUpper(a.Level)
}

func WriteAlertHTML(w io.Writer, a Alert) error {
	c := cardData{Label: mailLevel(a), Title: a.Title, Level: strings.ToUpper(a.Level), Target: a.Target, When: a.Timestamp.UTC().Format("2006-01-02 15:04 UTC"), Incident: a.Incident}
	if a.Language == "de" {
		c.When = a.Timestamp.UTC().Format("02.01.2006 15:04 UTC")
	}
	for _, part := range strings.Split(strings.ReplaceAll(a.Message, "\r\n", "\n"), "\n\n") {
		heading, body, ok := strings.Cut(part, "\n")
		if !ok || len(heading) > 80 {
			heading = ""
			body = part
		}
		c.Blocks = append(c.Blocks, cardBlock{heading, body})
	}
	return mailCard.Execute(w, c)
}

func writeAlternative(w io.Writer, a Alert) error {
	m := multipart.NewWriter(w)
	if _, err := fmt.Fprintf(w, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", m.Boundary()); err != nil {
		return err
	}
	for _, kind := range []string{"text/plain", "text/html"} {
		part, err := m.CreatePart(textproto.MIMEHeader{"Content-Type": {kind + "; charset=UTF-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		qp := quotedprintable.NewWriter(part)
		if kind == "text/plain" {
			_, err = fmt.Fprintf(qp, "%s · %s\n%s · %s\n\n%s\n\n%s\n", mailLevel(a), a.Title, a.Target, a.Timestamp.UTC().Format(time.RFC3339), a.Message, a.Incident)
		} else {
			err = WriteAlertHTML(qp, a)
		}
		if err != nil {
			return err
		}
		if err = qp.Close(); err != nil {
			return err
		}
	}
	return m.Close()
}
