package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
)

func TestInventorySharedByFiveViewsOfOneHundredProjects(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "local.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	cfg := config.DefaultConfig()
	cfg.Server.BasePath = dir
	s := &Server{cfg: cfg, db: d}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FIXTURE_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\necho ps >> \"$FIXTURE_DIR/calls\"\ncat \"$FIXTURE_DIR/rows\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var rows strings.Builder
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("app-%03d", i)
		path := filepath.Join(dir, name)
		if err := d.CreateProject(&db.Project{Name: name, ProjectPath: path}); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(&rows).Encode(map[string]string{"project": name, "directory": path}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "rows"), []byte(rows.String()), 0600); err != nil {
		t.Fatal(err)
	}
	var durations [50]time.Duration
	var wg sync.WaitGroup
	for client := 0; client < 5; client++ {
		wg.Go(func() {
			for i := 0; i < 10; i++ {
				start := time.Now()
				w := httptest.NewRecorder()
				s.handleListProjects(w, httptest.NewRequest("GET", "/api/projects", nil))
				var list []apiProject
				if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 100 || !list[0].ContainersKnown || list[0].Containers != 1 {
					t.Errorf("incomplete inventory")
					return
				}
				w = httptest.NewRecorder()
				s.handleServerStatus(w, httptest.NewRequest("GET", "/api/status", nil))
				var status apiStatus
				if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || !status.ContainersKnown || status.Containers != 100 {
					t.Errorf("wrong status")
					return
				}
				durations[client*10+i] = time.Since(start)
			}
		})
	}
	wg.Wait()
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || strings.Count(string(calls), "ps") != 1 {
		t.Fatalf("Docker calls %q: %v", calls, err)
	}
	sort.Slice(durations[:], func(i, j int) bool { return durations[i] < durations[j] })
	t.Logf("100 registered projects; 5 simultaneous API clients; 50 list+status pairs; Docker calls=1; p95=%s; snapshot age=%s", durations[47], time.Since(s.inventory.last.checked))
	if err := os.Remove(filepath.Join(dir, "rows")); err != nil {
		t.Fatal(err)
	}
	s.inventory.last.checked = time.Time{}
	if got := s.inventory.snapshot(t.Context()); got.known || got.counts != nil {
		t.Fatal("unreachable Docker reported as zero containers")
	}
}
