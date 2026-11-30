package db

import (
	"fmt"
	"testing"
)

func TestResolveBackupRecordSearchesFullProjectHistory(t *testing.T) {
	database := newTestDB(t)
	project := Project{Name: "calendar"}
	other := Project{Name: "monitor"}
	for _, p := range []*Project{&project, &other} {
		if err := database.CreateProject(p); err != nil {
			t.Fatal(err)
		}
	}
	save := func(projectID, id string) {
		t.Helper()
		if err := database.CreateBackupRecord(&BackupRecord{ID: id, ProjectID: projectID}); err != nil {
			t.Fatal(err)
		}
	}
	save(project.ID, "old-exact")
	save(project.ID, "old-exact-extended")
	save(other.ID, "outside")
	for i := 0; i < 60; i++ {
		save(project.ID, fmt.Sprintf("recent-%02d", i))
	}
	for _, test := range []struct{ prefix, want string }{{"old-exact", "old-exact"}, {"old-exact-e", "old-exact-extended"}, {"old-", ""}, {"outside", ""}, {"", ""}, {"%", ""}} {
		result, err := database.ResolveBackupRecord(project.ID, test.prefix)
		if test.want == "" {
			if err == nil {
				t.Errorf("accepted ambiguous, absent or empty prefix %q", test.prefix)
			}
		} else if err != nil || result.ID != test.want {
			t.Errorf("%q: result=%v err=%v", test.prefix, result, err)
		}
	}
}
