package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/db"
	"github.com/fleetdeck/fleetdeck/internal/releasejob"
	"github.com/spf13/cobra"
)

type registeredInventoryProject struct{ project releasejob.Project }

func (r registeredInventoryProject) GetReleaseProject(name string) (releasejob.Project, error) {
	if name != r.project.Name {
		return releasejob.Project{}, errors.New("unexpected inventory project")
	}
	return r.project, nil
}

func trustedEnrollmentPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("root-owned absolute enrollment paths required")
	}
	for p := path; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 || (p == path && !info.Mode().IsRegular()) || (p != path && !info.IsDir()) {
			return errors.New("unsafe host enrollment path")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return nil
}

var releaseEnrollExistingCmd = &cobra.Command{
	Use: "enroll-existing -", Short: "Record a separately authorized observation of an existing production release", Args: cobra.ExactArgs(1),
	PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
		if os.Geteuid() != 0 {
			return errors.New("existing release enrollment requires a personal host administrator")
		}
		path := cfgFile
		if path == "" {
			path = config.DefaultConfigPath
		}
		if err := trustedEnrollmentPath(path); err != nil {
			return err
		}
		var err error
		cfg, err = config.Load(path)
		return err
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		if args[0] != "-" {
			return errors.New("existing inventory enrollment only accepts a v4 request on stdin")
		}
		req, err := releasejob.Decode(cmd.InOrStdin())
		if err != nil {
			return err
		}
		if _, err = releasejob.EnrollmentPolicy(cfg, req); err != nil {
			return err
		}
		raw, err := enrollInventory(cmd.Context(), cfg, req)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
		return err
	},
}

func enrollInventory(ctx context.Context, cfg *config.Config, req releasejob.Request) (json.RawMessage, error) {
	path := cfg.DBPath()
	if err := trustedEnrollmentPath(path); err != nil {
		return nil, err
	}
	original, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	reader, err := db.OpenReadOnly(path)
	if err != nil {
		return nil, err
	}
	reg, receipt, err := reader.InventoryRegistration(ctx, req)
	reader.Close()
	if err != nil || receipt != nil {
		return receipt, err
	}
	project := registeredInventoryProject{releasejob.Project{Name: req.Target.ID, Path: reg.Path}}
	runtime := releasejob.NewComposeRuntime(cfg, project)
	observation, err := runtime.ObserveExisting(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := trustedEnrollmentPath(path); err != nil {
		return nil, err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(original, current) {
		return nil, errors.New("host inventory file changed during observation")
	}
	writer, err := db.OpenInventoryWriter(path)
	if err != nil {
		return nil, err
	}
	defer writer.Close()
	return writer.RecordInventory(ctx, req, reg, observation)
}
