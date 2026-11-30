package securitywatch

import (
	"sort"
	"time"
)

// ServiceCase links observations of one image finding across container replacement.
// A clearance requires the entire observed service to run a different, checked image.
type ServiceCase struct {
	Project          string    `json:"project"`
	Service          string    `json:"service"`
	Finding          string    `json:"finding"`
	Severity         string    `json:"severity"`
	FirstSeen        time.Time `json:"first_seen"`
	LastSeen         time.Time `json:"last_seen"`
	AffectedImage    string    `json:"affected_image"`
	ReplacementImage string    `json:"replacement_image,omitempty"`
	Status           string    `json:"status"`
}

func (s *State) observeCases(report Report) {
	type key struct{ project, service, finding string }
	type service struct{ project, name string }
	images := make(map[string]Image, len(report.Images))
	for _, image := range report.Images {
		images[image.ID] = image
	}
	// An empty identity means the replicas disagree or the scan is incomplete.
	active := map[service]string{}
	tracked := map[key]ServiceCase{}
	for _, item := range s.Cases {
		tracked[key{item.Project, item.Service, item.Finding}] = item
	}
	seen := map[key]bool{}
	for _, container := range report.Containers {
		if !labelToken.MatchString(container.Project) || !labelToken.MatchString(container.Service) {
			continue
		}
		svc := service{container.Project, container.Service}
		image, ok := images[container.ImageID]
		id := container.ImageID
		if !ok || image.Status != "checked" {
			id = ""
		}
		if previous, exists := active[svc]; exists && previous != id {
			id = ""
		}
		active[svc] = id
		if !ok || image.Status != "checked" {
			continue
		}
		for _, f := range image.Findings {
			k := key{svc.project, svc.name, f.ID}
			item, ok := tracked[k]
			if !ok {
				if len(tracked) >= 2000 {
					s.CasesLimited = true
					continue
				}
				item = ServiceCase{Project: svc.project, Service: svc.name, Finding: f.ID, FirstSeen: report.CheckedAt}
			}
			item.LastSeen = report.CheckedAt
			item.Status = "observed"
			item.Severity = f.Severity
			item.ReplacementImage = ""
			item.AffectedImage = image.ID
			tracked[k] = item
			seen[k] = true
		}
	}
	s.Cases = nil
	for k, item := range tracked {
		if !seen[k] {
			item.Status = "not_observed"
			item.ReplacementImage = ""
			current := active[service{k.project, k.service}]
			if report.Inventory.Status == "checked" && current != "" && current != item.AffectedImage {
				item.Status = "replacement_scan_clear"
				item.ReplacementImage = current
			}
		}
		s.Cases = append(s.Cases, item)
	}
	// Keep active, high-impact findings before older observations.
	sort.Slice(s.Cases, func(i, j int) bool {
		a, b := s.Cases[i], s.Cases[j]
		if !a.LastSeen.Equal(b.LastSeen) {
			return a.LastSeen.After(b.LastSeen)
		}
		if a.Severity != b.Severity {
			return a.Severity < b.Severity
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Finding < b.Finding
	})
	if len(s.Cases) > 1000 {
		s.Cases = s.Cases[:1000]
		s.CasesLimited = true
	}
}
