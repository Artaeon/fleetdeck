package templates

import (
	"bytes"
	"fmt"
	"sort"
	"text/template"
)

type TemplateData struct {
	Name            string
	Domain          string
	PostgresVersion string
}

type Template struct {
	Files       map[string]string
	Version     string
	License     string
	Stage       string
	Upstream    string
	Port        int
	Name        string
	Description string
	Dockerfile  string
	Compose     string
	Workflow    string
	EnvTemplate string
	GitIgnore   string
}

var registry = map[string]*Template{}

func Register(t *Template) {
	registry[t.Name] = t
}

func Get(name string) (*Template, error) {
	t, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("template %q not found", name)
	}
	return t, nil
}

func List() []*Template {
	var templates []*Template
	for _, t := range registry {
		templates = append(templates, t)
	}
	sort.Slice(templates, func(i, j int) bool { return templates[i].Name < templates[j].Name })
	return templates
}

func Render(tmpl string, data TemplateData) (string, error) {
	t, err := template.New("").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
