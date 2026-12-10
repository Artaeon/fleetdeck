package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const installedCLI = "/usr/local/bin/fleetdeck"

// A separately deployed notifier must report the installed CLI's actual build.
// Do not accept an arbitrary executable path from config or the environment.
func installedBuild(ctx context.Context) (string, string, error) {
	fail := errors.New("cannot establish the installed FleetDeck build")
	for p := installedCLI; ; p = filepath.Dir(p) {
		i, e := os.Lstat(p)
		if e != nil || i.Mode().Perm()&0022 != 0 || i.Sys().(*syscall.Stat_t).Uid != 0 || (p == installedCLI && !i.Mode().IsRegular()) || (p != installedCLI && !i.IsDir()) {
			return "", "", fail
		}
		if p == "/" {
			break
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, installedCLI, "version", "--json")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	out, e := cmd.Output()
	if e != nil || len(out) > 8192 {
		return "", "", fail
	}
	var v struct{ Version, Commit string }
	if json.Unmarshal(out, &v) != nil || !regexp.MustCompile("^(dev|v?[0-9]+\\.[0-9]+\\.[0-9]+([-+][A-Za-z0-9.-]+)?)$").MatchString(v.Version) || !regexp.MustCompile("^[0-9a-f]{40}$").MatchString(v.Commit) {
		return "", "", fail
	}
	return v.Version, v.Commit, nil
}
