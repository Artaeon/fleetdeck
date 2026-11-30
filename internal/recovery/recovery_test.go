package recovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture() (Objective, Evidence) {
	id := Identity{Project: "pilot", Probe: "booking", Manifest: strings.Repeat("a", 64)}
	digest := strings.Repeat("b", 64)
	return Objective{Owner: "team", Probe: "booking", RTO: "1s", RPO: "200ms", MaxAge: "1h", Uploads: true}, Evidence{
		Source:   Source{Identity: id, Host: strings.Repeat("1", 64), Point: 1000, Outage: 1200, Items: []Item{{"entry", "record", 1000, digest}, {"file", "upload", 999, digest}, {"later", "record", 1100, digest}}},
		Restored: Restored{Identity: id, Host: strings.Repeat("2", 64), Outage: 1200, Read: 1450, Write: 2200, WriteExpected: strings.Repeat("c", 64), WriteObserved: strings.Repeat("c", 64), Observed: map[string]string{"entry": digest, "file": digest, "later": "missing"}}}
}
func TestObjectiveBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		change       func(*Objective, *Evidence)
	}{
		{"inclusive limits", "passed", func(o *Objective, e *Evidence) {}},
		{"slow write", "failed", func(o *Objective, e *Evidence) { e.Restored.Write++ }},
		{"old checkpoint", "failed", func(o *Objective, e *Evidence) { o.RPO = "199ms" }},
		{"missing booking", "failed", func(o *Objective, e *Evidence) { e.Restored.Observed["entry"] = "missing" }},
		{"corrupt upload", "failed", func(o *Objective, e *Evidence) { e.Restored.Observed["file"] = strings.Repeat("e", 64) }},
		{"unknown upload", "failed", func(o *Objective, e *Evidence) { delete(e.Restored.Observed, "file") }},
		{"unconfirmed write", "failed", func(o *Objective, e *Evidence) { e.Restored.WriteObserved = "" }},
		{"stale", "stale", func(o *Objective, e *Evidence) { o.MaxAge = "1ms" }},
		{"same host", "unverified", func(o *Objective, e *Evidence) { e.Restored.Host = e.Source.Host }},
		{"different outage", "unverified", func(o *Objective, e *Evidence) { e.Restored.Outage++ }},
		{"future receipt", "unverified", func(o *Objective, e *Evidence) { e.Restored.Write = 4000 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, e := fixture()
			tc.change(&o, &e)
			r, err := Assess("pilot", o, e, time.UnixMilli(3000))
			if (err != nil) != (tc.status == "unverified") || r.Status != tc.status {
				t.Fatalf("%+v %v", r, err)
			}
			if r.Status == "passed" && r.MissingLater != 1 {
				t.Fatal("missing post-checkpoint write not reported")
			}
		})
	}
}
func TestLatestRecordAndPolicyChanges(t *testing.T) {
	o, e := fixture()
	dir := filepath.Join(t.TempDir(), "state")
	cfg := Config{Directory: dir, Projects: map[string]Objective{"pilot": o}}
	now := time.UnixMilli(3000)
	if cfg.Report("pilot", now).Status != "never_tested" {
		t.Fatal("missing evidence")
	}
	for range 2 {
		if err := cfg.Record("pilot", e, now); err != nil {
			t.Fatal(err)
		}
	}
	o.RTO = "200ms"
	cfg.Projects["pilot"] = o
	if cfg.Report("pilot", now).Status != "failed" {
		t.Fatal("policy change did not invalidate success")
	}
	e.Restored.Observed["file"] = "missing"
	if cfg.Record("pilot", e, now) == nil {
		t.Fatal("conflicting receipt accepted")
	}
	e.Source.Outage++
	e.Restored.Outage++
	if err := cfg.Record("pilot", e, now); err != nil {
		t.Fatal(err)
	}
	if v := cfg.Report("pilot", now); v.MissingUploads != 1 || v.Status != "failed" {
		t.Fatal(v)
	}
	e.Source.Outage -= 2
	e.Restored.Outage -= 2
	if cfg.Record("pilot", e, now) == nil {
		t.Fatal("older receipt accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "pilot.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg.Report("pilot", now).Status != "unverified" {
		t.Fatal("invalid receipt")
	}
}
