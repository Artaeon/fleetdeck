package server

import (
	"net/http"

	"github.com/fleetdeck/fleetdeck/internal/templates"
)

type apiTemplate struct {
	Version     string `json:"version,omitempty"`
	License     string `json:"license,omitempty"`
	Upstream    string `json:"upstream,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Port        int    `json:"port,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	tmplList := templates.List()
	result := make([]apiTemplate, 0, len(tmplList))
	for _, t := range tmplList {
		result = append(result, apiTemplate{
			Name: t.Name, Version: t.Version, License: t.License, Upstream: t.Upstream, Stage: t.Stage, Port: t.Port,
			Description: t.Description,
		})
	}
	writeJSON(w, result)
}
