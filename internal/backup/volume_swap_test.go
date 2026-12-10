package backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestVolumeSwapKeepsPreviousDataOnFailure(t *testing.T) {
	for _, scenario := range []string{"success", "bad-archive", "existing-work", "activation-error", "rollback-error"} {
		t.Run(scenario, func(t *testing.T) {
			dir, src, tools := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(path, value string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(value), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(dir, ".original"), "old")
			write(filepath.Join(src, "new data"), "new")
			archive := filepath.Join(tools, "data.tar.gz")
			if err := exec.Command("tar", "czf", archive, "-C", src, ".").Run(); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(dir, ".fleetdeck-restore")
			switch scenario {
			case "bad-archive":
				write(archive, "invalid")
			case "existing-work":
				if os.Mkdir(work, 0700) != nil {
					t.Fatal("fixture")
				}
				write(filepath.Join(work, "evidence"), "old")
			case "activation-error", "rollback-error":
				mv, err := exec.LookPath("mv")
				if err != nil {
					t.Fatal(err)
				}
				script := "#!/bin/sh\ncase \"$1\" in .fleetdeck-restore/new/*) exit 1;; esac\n"
				if scenario == "rollback-error" {
					script += "case \"$1\" in .fleetdeck-restore/previous/*) exit 1;; esac\n"
				}
				write(filepath.Join(tools, "mv"), script+"exec "+mv+" \"$@\"\n")
			}
			cmd := exec.Command("sh", "-c", volumeSwap, "restore", dir, archive)
			cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"), "COPYFILE_DISABLE=1")
			out, err := cmd.CombinedOutput()
			if (scenario == "success") != (err == nil) {
				t.Fatalf("swap %v %s", err, out)
			}
			path, want := filepath.Join(dir, ".original"), "old"
			if scenario == "success" {
				path, want = filepath.Join(dir, "new data"), "new"
			}
			if scenario == "rollback-error" {
				path = filepath.Join(work, "previous", ".original")
			}
			if scenario == "existing-work" {
				path = filepath.Join(work, "evidence")
			}
			if b, e := os.ReadFile(path); e != nil || string(b) != want {
				t.Fatal("missing recoverable data", e)
			}
		})
	}
}
