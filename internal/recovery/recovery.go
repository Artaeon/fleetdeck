// Package recovery compares application-level acknowledgements across an isolated restore.
package recovery

import (
	"fmt"
	"regexp"
	"time"
)

var label = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var sha = regexp.MustCompile(`^[0-9a-f]{64}$`)

type Config struct {
	Directory string               `toml:"directory"`
	Projects  map[string]Objective `toml:"projects"`
}
type Objective struct {
	Owner   string `toml:"owner" json:"owner"`
	Probe   string `toml:"probe" json:"probe"`
	RTO     string `toml:"rto" json:"rto"`
	RPO     string `toml:"rpo" json:"rpo"`
	MaxAge  string `toml:"max_age" json:"max_age"`
	Uploads bool   `toml:"uploads" json:"uploads"`
}
type Item struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Confirmed int64  `json:"confirmed_ms"`
	Digest    string `json:"sha256"`
}
type Identity struct {
	Project  string `json:"project"`
	Probe    string `json:"probe"`
	Manifest string `json:"manifest_sha256"`
}
type Source struct {
	Identity
	Host   string `json:"source_host"`
	Point  int64  `json:"checkpoint_ms"`
	Outage int64  `json:"outage_ms"`
	Items  []Item `json:"expected"`
}
type Restored struct {
	Outage int64 `json:"outage_ms"`
	Identity
	Host  string `json:"standby_host"`
	Read  int64  `json:"read_ms"`
	Write int64  `json:"write_ms"`
	// Each value is the SHA-256 of the business response, or "missing" after an authoritative lookup.
	Observed      map[string]string `json:"observed"`
	WriteExpected string            `json:"write_expected_sha256"`
	WriteObserved string            `json:"write_observed_sha256"`
}
type Evidence struct {
	Source   Source   `json:"source"`
	Restored Restored `json:"restored"`
}
type Result struct {
	Project        string    `json:"project"`
	Objective      Objective `json:"objective"`
	Status         string    `json:"status"`
	Reasons        []string  `json:"reasons,omitempty"`
	Checked        int64     `json:"checked_ms,omitempty"`
	Age            *int64    `json:"age_ms,omitempty"`
	Read           *int64    `json:"read_after_outage_ms,omitempty"`
	RTO            *int64    `json:"write_verified_after_outage_ms,omitempty"`
	RPO            *int64    `json:"recovery_point_age_ms,omitempty"`
	MissingRecords int       `json:"missing_records_before_point"`
	MissingUploads int       `json:"missing_uploads_before_point"`
	Changed        int       `json:"changed_before_point"`
	MissingLater   int       `json:"acknowledged_missing_after_point"`
}

func (o Objective) limits() (time.Duration, time.Duration, time.Duration, error) {
	r, e1 := time.ParseDuration(o.RTO)
	p, e2 := time.ParseDuration(o.RPO)
	age, e3 := time.ParseDuration(o.MaxAge)
	if !label.MatchString(o.Owner) || !label.MatchString(o.Probe) || e1 != nil || e2 != nil || e3 != nil || r < time.Millisecond || p < 0 || age < time.Millisecond {
		return 0, 0, 0, fmt.Errorf("invalid recovery objective")
	}
	return r, p, age, nil
}

// Assess accepts an explicit absence only from a completed business lookup. Missing observations are unknown.
func Assess(project string, o Objective, e Evidence, now time.Time) (Result, error) {
	s, t := e.Source, e.Restored
	v := Result{Project: project, Objective: o, Status: "unverified"}
	rto, rpo, maxAge, err := o.limits()
	if err != nil {
		return v, err
	}
	if !label.MatchString(project) || s.Project != project || s.Identity != t.Identity || s.Outage != t.Outage || s.Probe != o.Probe || !sha.MatchString(s.Manifest) || !sha.MatchString(s.Host) || !sha.MatchString(t.Host) || s.Host == t.Host {
		return v, fmt.Errorf("evidence identity mismatch")
	}
	if s.Point <= 0 || s.Outage < s.Point || t.Read < s.Outage || t.Write < t.Read || t.Write > now.UnixMilli() {
		return v, fmt.Errorf("invalid recovery timeline")
	}
	if len(s.Items) == 0 || len(s.Items) > 256 || len(t.Observed) > len(s.Items) {
		return v, fmt.Errorf("invalid evidence inventory")
	}
	seen := map[string]bool{}
	var records, uploads, unknown int
	for _, i := range s.Items {
		if !label.MatchString(i.ID) || seen[i.ID] || (i.Kind != "record" && i.Kind != "upload") || !sha.MatchString(i.Digest) || i.Confirmed <= 0 || i.Confirmed > s.Outage {
			return v, fmt.Errorf("invalid expected item")
		}
		seen[i.ID] = true
		observed, ok := t.Observed[i.ID]
		if ok && observed != "missing" && !sha.MatchString(observed) {
			return v, fmt.Errorf("invalid observation")
		}
		if i.Confirmed <= s.Point {
			if i.Kind == "record" {
				records++
			} else {
				uploads++
			}
		}
		switch {
		case !ok:
			unknown++
		case i.Confirmed > s.Point:
			if observed == "missing" {
				v.MissingLater++
			} else if observed != i.Digest {
				v.Reasons = append(v.Reasons, "changed_after_point")
			}
		case observed == "missing":
			if i.Kind == "record" {
				v.MissingRecords++
			} else {
				v.MissingUploads++
			}
		case observed != i.Digest:
			v.Changed++
		}
	}
	for id := range t.Observed {
		if !seen[id] {
			return v, fmt.Errorf("unexpected observation")
		}
	}
	v.Checked = t.Write
	age, read, write, point := now.UnixMilli()-t.Write, t.Read-s.Outage, t.Write-s.Outage, s.Outage-s.Point
	v.Age = &age
	v.Read = &read
	v.RPO = &point
	if !sha.MatchString(t.WriteExpected) || t.WriteExpected != t.WriteObserved {
		v.Reasons = append(v.Reasons, "write_unverified")
	} else {
		v.RTO = &write
		if write > rto.Milliseconds() {
			v.Reasons = append(v.Reasons, "rto_exceeded")
		}
	}
	if point > rpo.Milliseconds() {
		v.Reasons = append(v.Reasons, "rpo_exceeded")
	}
	if v.MissingRecords+v.MissingUploads+v.Changed > 0 {
		v.Reasons = append(v.Reasons, "integrity_failed")
	}
	if unknown > 0 || records == 0 || (o.Uploads && uploads == 0) {
		v.Reasons = append(v.Reasons, "incomplete_coverage")
	}
	v.Status = "passed"
	if len(v.Reasons) > 0 {
		v.Status = "failed"
	}
	if age > maxAge.Milliseconds() {
		v.Status = "stale"
		v.Reasons = append(v.Reasons, "evidence_expired")
	}
	return v, nil
}
