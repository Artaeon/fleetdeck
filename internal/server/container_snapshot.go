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
	cmd := exec.CommandContext(ctx, "docker", "ps", "--filter", "label=com.docker.compose.project", "--format", `{{json (.Label "com.docker.compose.project.working_dir")}}`)
	pipe, err := cmd.StdoutPipe()
	if err == nil && cmd.Start() == nil {
		limited := &io.LimitedReader{R: pipe, N: 4 << 20}
		decoder := json.NewDecoder(limited)
		for {
			var path string
			err := decoder.Decode(&path)
			if err == io.EOF {
				snapshot.known = limited.N > 0
				break
			}
			if err != nil || !filepath.IsAbs(strings.TrimSpace(path)) {
				break
			}
			snapshot.counts[filepath.Clean(path)]++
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
