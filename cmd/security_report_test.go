package cmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecurityReportDoesNotInitializeHostConfiguration(t *testing.T) {
	c := newSecurityReportCmd()
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs([]string{"--input", "node-a=" + filepath.Join(t.TempDir(), "missing.json"), "--language", "de"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ungeklärte") || !strings.Contains(out.String(), "Nicht erfasst") {
		t.Fatal(out.String())
	}
}

func TestTelegramCalendarCLI(t *testing.T) {
	input := "node-a=" + filepath.Join(t.TempDir(), "absent")
	for _, edition := range []string{"daily", "weekly", "monthly"} {
		c := newSecurityReportCmd()
		var pdf bytes.Buffer
		c.SetOut(&pdf)
		c.SetArgs([]string{"--edition", edition, "--input", input, "--telegram-pdf", "--language", "de", "--timezone", "Europe/Vienna", "--format", "pdf"})
		if err := c.Execute(); err != nil || !bytes.HasPrefix(pdf.Bytes(), []byte("%PDF-1.")) || !bytes.HasSuffix(pdf.Bytes(), []byte("%%EOF\n")) {
			t.Fatal(edition, err)
		}
	}
	for _, flags := range [][]string{{"--telegram-pdf"}, {"--edition", "monthly", "--channel", "email", "--telegram-pdf"}, {"--edition", "daily", "--telegram-view-dir", "/view"}, {"--edition", "monthly", "--telegram-pdf", "--telegram-view-dir", "relative"}} {
		c := newSecurityReportCmd()
		c.SetArgs(append([]string{"--input", input}, flags...))
		var discarded bytes.Buffer
		c.SetOut(&discarded)
		c.SetErr(&discarded)
		if c.Execute() == nil {
			t.Fatal("accepted incompatible flags", flags)
		}
	}
}
