package securitywatch

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
)

// TriageMetadata belongs to the local operator. It never enters watcher notifications or observer exports.
type TriageMetadata struct {
	KEV        map[string]bool    `json:"-"`
	Services   []ServiceOwner     `json:"services"`
	Exceptions []FindingException `json:"exceptions"`
}
type ServiceOwner struct {
	Project     string `json:"project"`
	Service     string `json:"service"`
	Environment string `json:"environment"`
	Owner       string `json:"owner"`
	Exposure    string `json:"exposure"`
}
type FindingException struct {
	Project string    `json:"project"`
	Service string    `json:"service"`
	Finding string    `json:"finding"`
	Image   string    `json:"image"`
	Owner   string    `json:"owner"`
	Reason  string    `json:"reason"`
	Expires time.Time `json:"expires"`
}

func ReadTriageMetadata(path string) (TriageMetadata, error) {
	var m TriageMetadata
	data, err := deliverystate.ReadBytes(path, 512<<10)
	if err != nil {
		return m, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&m) != nil || decoder.Decode(new(any)) != io.EOF {
		return m, errors.New("invalid triage metadata")
	}
	seen := map[[2]string]bool{}
	for _, s := range m.Services {
		k := [2]string{s.Project, s.Service}
		if seen[k] || !labelToken.MatchString(s.Project) || !labelToken.MatchString(s.Service) || strings.TrimSpace(s.Owner) == "" || !slices.Contains([]string{"public", "private", "unknown"}, s.Exposure) || s.Environment == "" {
			return m, errors.New("invalid or duplicate triage service")
		}
		seen[k] = true
	}
	exceptions := map[[4]string]bool{}
	for _, e := range m.Exceptions {
		k := [4]string{e.Project, e.Service, e.Finding, e.Image}
		if exceptions[k] || !seen[[2]string{e.Project, e.Service}] || !findingID.MatchString(e.Finding) || !imageIDPattern.MatchString(e.Image) || e.Expires.IsZero() || strings.TrimSpace(e.Reason) == "" || strings.TrimSpace(e.Owner) == "" {
			return m, errors.New("invalid or duplicate finding exception")
		}
		exceptions[k] = true
	}
	return m, nil
}

type KEVSource struct {
	Version  string    `json:"version"`
	Released time.Time `json:"released_at"`
	SHA256   string    `json:"sha256"`
}

func ReadKEV(path string) (map[string]bool, *KEVSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil || len(data) > 16<<20 {
		return nil, nil, errors.New("cannot read bounded KEV catalog")
	}
	var c struct {
		CatalogVersion  string
		DateReleased    time.Time
		Count           int
		Vulnerabilities []struct{ CVEID string }
	}
	if json.Unmarshal(data, &c) != nil || c.CatalogVersion == "" || len(c.CatalogVersion) > 64 || c.DateReleased.IsZero() || c.DateReleased.After(time.Now().Add(time.Minute)) || len(c.Vulnerabilities) == 0 || len(c.Vulnerabilities) != c.Count {
		return nil, nil, errors.New("incomplete KEV catalog")
	}
	ids := map[string]bool{}
	for _, v := range c.Vulnerabilities {
		if !cveID.MatchString(v.CVEID) || ids[v.CVEID] {
			return nil, nil, errors.New("invalid or duplicate KEV identifier")
		}
		ids[v.CVEID] = true
	}
	return ids, &KEVSource{Version: c.CatalogVersion, Released: c.DateReleased.UTC(), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

var cveID = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

type Action struct {
	KEVListed *bool `json:"kev_listed,omitempty"`
	ServiceOwner
	Finding      string            `json:"finding"`
	Image        string            `json:"image"`
	Severity     string            `json:"severity"`
	Source       string            `json:"source"`
	FixAvailable bool              `json:"package_fix_reported"`
	Exception    *FindingException `json:"exception,omitempty"`
	Deferred     bool              `json:"deferred,omitempty"`
}

func Prioritize(containers []Container, images []Image, meta TriageMetadata, now time.Time) ([]Action, []Action) {
	owners := map[[2]string]ServiceOwner{}
	exceptions := map[[4]string]*FindingException{}
	for _, s := range meta.Services {
		owners[[2]string{s.Project, s.Service}] = s
	}
	for i, e := range meta.Exceptions {
		exceptions[[4]string{e.Project, e.Service, e.Finding, e.Image}] = &meta.Exceptions[i]
	}
	byID := map[string]Image{}
	fixes := map[[2]string]bool{}
	for _, img := range images {
		byID[img.ID] = img
		for _, pkg := range img.Packages {
			if pkg.Fixed != "" {
				fixes[[2]string{img.ID, pkg.ID}] = true
			}
		}
	}
	actions := []Action{}
	seen := map[[4]string]bool{}
	for _, c := range containers {
		if c.Project == "" || c.Service == "" {
			continue
		}
		owner, ok := owners[[2]string{c.Project, c.Service}]
		if !ok {
			owner = ServiceOwner{Project: c.Project, Service: c.Service, Owner: "unknown", Environment: "unknown", Exposure: "unknown"}
		}
		add := func(source string, findings []Finding) {
			for _, f := range findings {
				key := [4]string{c.Project, c.Service, f.ID, c.ImageID}
				if seen[key] {
					continue
				}
				seen[key] = true
				ex := exceptions[key]
				var kev *bool
				if meta.KEV != nil && cveID.MatchString(f.ID) {
					listed := meta.KEV[f.ID]
					kev = &listed
				}
				actions = append(actions, Action{KEVListed: kev, ServiceOwner: owner, Finding: f.ID, Image: c.ImageID, Severity: f.Severity, Source: source, FixAvailable: fixes[[2]string{c.ImageID, f.ID}], Exception: ex, Deferred: ex != nil && now.Before(ex.Expires)})
			}
		}
		add("docker_inspect", c.Findings)
		if img := byID[c.ImageID]; img.Status == "checked" {
			add("trivy", img.Findings)
		}
	}
	sort.Slice(actions, func(i, j int) bool {
		a, b := actions[i], actions[j]
		if a.Deferred != b.Deferred {
			return !a.Deferred
		}
		aListed := a.KEVListed != nil && *a.KEVListed
		bListed := b.KEVListed != nil && *b.KEVListed
		if aListed != bListed {
			return aListed
		}
		if a.Severity != b.Severity {
			return a.Severity < b.Severity
		}
		if (a.Exposure == "public") != (b.Exposure == "public") {
			return a.Exposure == "public"
		}
		if a.FixAvailable != b.FixAvailable {
			return a.FixAvailable
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		if a.Finding != b.Finding {
			return a.Finding < b.Finding
		}
		return a.Image < b.Image
	})
	top := []Action{}
	for _, a := range actions {
		if a.Deferred || len(top) == 3 {
			break
		}
		top = append(top, a)
	}
	return actions, top
}
