package securitywatch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

var candidateTag = regexp.MustCompile("^v?(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-rc\\.([1-9][0-9]*|0))?$")

// This channel is an explicit opt-in for installations already using numbered
// release candidates. Never select drafts, betas or arbitrary tag names.
func (c *Checker) candidateRelease(ctx context.Context, repo, installed string) Check {
	r := Check{Installed: installed, Status: "unknown", Code: "candidate_release_unavailable"}
	if !repositoryPattern.MatchString(repo) || strings.Contains(repo, "..") || !candidateTag.MatchString(installed) {
		return r
	}
	current, err := semver.StrictNewVersion(strings.TrimPrefix(installed, "v"))
	if err != nil {
		return r
	}
	var best *semver.Version
	var tag string
	for page := 1; page <= 10; page++ {
		req, e := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/repos/%s/releases?per_page=100&page=%d", c.API, repo, page), nil)
		if e != nil {
			return r
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		res, e := c.HTTP.Do(req)
		if e != nil {
			return r
		}
		b, e := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
		res.Body.Close()
		if e != nil || len(b) > 4<<20 || res.StatusCode != 200 {
			return r
		}
		var items []struct {
			Tag   string `json:"tag_name"`
			Draft bool   `json:"draft"`
			Pre   bool   `json:"prerelease"`
		}
		if json.Unmarshal(b, &items) != nil || len(items) > 100 {
			return r
		}
		for _, it := range items {
			if it.Draft || !candidateTag.MatchString(it.Tag) || it.Pre != strings.Contains(it.Tag, "-rc.") {
				continue
			}
			v, e := semver.StrictNewVersion(strings.TrimPrefix(it.Tag, "v"))
			if e == nil && (best == nil || v.GreaterThan(best)) {
				best = v
				tag = it.Tag
			}
		}
		if len(items) < 100 || !strings.Contains(res.Header.Get("Link"), `rel="next"`) {
			if best == nil {
				return r
			}
			r.Latest = tag
			r.Code = "release_candidate_channel"
			if best.GreaterThan(current) {
				r.Status = "update_available"
			} else if best.Equal(current) {
				r.Status = "up_to_date"
			} else {
				r.Code = "installed_ahead_of_published_channel"
			}
			return r
		}
	}
	return r
}
