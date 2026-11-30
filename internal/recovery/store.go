package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
	"golang.org/x/sys/unix"
)

const limit = 128 << 10

func ReadJSON(path string, dst any) error {
	data, err := deliverystate.ReadBytes(path, limit)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err = d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing evidence data")
	}
	return nil
}
func (c Config) Validate() error {
	if len(c.Projects) > 256 {
		return fmt.Errorf("recovery supports at most 256 configured projects")
	}
	for project, o := range c.Projects {
		if _, err := c.path(project); err != nil {
			return err
		}
		if _, _, _, err := o.limits(); err != nil {
			return fmt.Errorf("project %s: %w", project, err)
		}
	}
	return nil
}
func (c Config) path(project string) (string, error) {
	if !label.MatchString(project) || !filepath.IsAbs(c.Directory) {
		return "", fmt.Errorf("invalid recovery project or state directory")
	}
	return filepath.Join(c.Directory, project+".json"), nil
}
func (c Config) Report(project string, now time.Time) Result {
	o := c.Projects[project]
	v := Result{Project: project, Objective: o, Status: "unverified"}
	p, err := c.path(project)
	if err != nil {
		return v
	}
	if _, _, _, err = o.limits(); err != nil {
		return v
	}
	var e Evidence
	if _, err = os.Lstat(c.Directory); errors.Is(err, os.ErrNotExist) {
		v.Status = "never_tested"
		return v
	}
	if err = ReadJSON(p, &e); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			v.Status = "never_tested"
		}
		return v
	}
	result, err := Assess(project, o, e, now)
	if err != nil {
		return v
	}
	return result
}
func (c Config) Reports(now time.Time) []Result {
	names := make([]string, 0, len(c.Projects))
	for name := range c.Projects {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []Result
	for _, name := range names {
		out = append(out, c.Report(name, now))
	}
	return out
}

// Record serializes independent writers on the private directory and preserves the newest drill.
func (c Config) Record(project string, e Evidence, now time.Time) error {
	if _, err := Assess(project, c.Projects[project], e, now); err != nil {
		return err
	}
	p, err := c.path(project)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(c.Directory, 0700); err != nil {
		return err
	}
	if err = deliverystate.PrivateDir(p); err != nil {
		return err
	}
	dir, err := os.Open(c.Directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	var old Evidence
	switch err = ReadJSON(p, &old); {
	case err == nil:
		if old.Source.Outage >= e.Source.Outage {
			if reflect.DeepEqual(old, e) {
				return nil
			}
			return fmt.Errorf("conflicting or older recovery evidence")
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	return deliverystate.Write(p, e, limit)
}
