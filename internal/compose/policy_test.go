package compose

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPlanFileSourcesStayInProject(t *testing.T) {
	root := t.TempDir()
	for _, fixture := range []struct {
		name, path string
		allowed    bool
	}{
		{"project file", filepath.Join(root, "configuration"), true},
		{"separate directory", filepath.Join(t.TempDir(), "configuration"), false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			plan, err := json.Marshal(map[string]any{"services": map[string]any{"app": map[string]string{"image": "fixture"}}, "configs": map[string]any{"settings": map[string]string{"file": fixture.path}}})
			if err != nil {
				t.Fatal(err)
			}
			if got := ValidatePlan(plan, root) == nil; got != fixture.allowed {
				t.Errorf("allowed=%v", got)
			}
		})
	}
	link := filepath.Join(root, "shortcut")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if projectPath(root, link, false) {
		t.Fatal("project root accepted as a single file or bind source")
	}
}
