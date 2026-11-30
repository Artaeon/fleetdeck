package server

import (
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type containerSnapshot struct {
	counts  map[string]int
	checked time.Time
	known   bool
	proxy   bool
}
type containerInventory struct {
	mu   sync.Mutex
	last containerSnapshot
}

func (cache *containerInventory) snapshot(ctx context.Context) containerSnapshot {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if time.Since(cache.last.checked) < 15*time.Second {
		return cache.last
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	snapshot := containerSnapshot{counts: map[string]int{}}
	// Compose supplies the working directory as a label, including on projects
	// whose operator has selected a custom Compose project name.
	cmd := exec.CommandContext(ctx, "docker", "ps", "--format", `{"project":{{json (.Label "com.docker.compose.project")}},"directory":{{json (.Label "com.docker.compose.project.working_dir")}},"proxy":{{json (.Label "io.fleetdeck.proxy")}},"name":{{json .Names}}}`)
	pipe, err := cmd.StdoutPipe()
	if err == nil && cmd.Start() == nil {
		limited := &io.LimitedReader{R: pipe, N: 4 << 20}
		decoder := json.NewDecoder(limited)
		for {
			var row struct{ Project, Directory, Proxy, Name string }
			err := decoder.Decode(&row)
			if err == io.EOF {
				snapshot.known = limited.N > 0
				break
			}
			if err != nil || (row.Project != "" && !filepath.IsAbs(row.Directory)) {
				break
			}
			snapshot.proxy = snapshot.proxy || row.Proxy == "true" || strings.Contains(row.Name, "traefik")
			if row.Project != "" {
				snapshot.counts[filepath.Clean(row.Directory)]++
			}
		}
		if !snapshot.known {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			snapshot.known = false
		}
	}
	if !snapshot.known {
		snapshot.counts = nil
	}
	snapshot.checked = time.Now().UTC()
	cache.last = snapshot
	return snapshot
}
