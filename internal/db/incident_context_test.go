package db

import (
	"testing"
	"time"
)

func TestIncidentContextIsBoundToOpeningAndMilestonesAreIdempotent(t *testing.T) {
	d := newTestDB(t)
	p := &Project{Name: "shop", ProjectPath: "/private/shop", Domain: "shop.example.test"}
	if err := d.CreateProject(p); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(time.Second).Truncate(time.Millisecond)
	for _, v := range []struct {
		id    string
		delta time.Duration
	}{{"before", -time.Microsecond}, {"after", time.Microsecond}} {
		if _, err := d.conn.Exec("INSERT INTO deployments (id,project_id,started_at) VALUES (?,?,?)", v.id, p.ID, at.Add(v.delta)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.conn.Exec("INSERT INTO backups (id,project_id,created_at,path,type,trigger_name) VALUES (?,?,?,'private','manual','user')", v.id, p.ID, at.Add(v.delta)); err != nil {
			t.Fatal(err)
		}
	}
	const id = "FD-0123456789ab"
	for i := 0; i < 2; i++ {
		if err := d.RecordIncidentAction("shop", id, at, "acknowledged", "operator-a"); err != nil {
			t.Fatal(err)
		}
	}
	ctx, err := d.IncidentContextAt("shop", id, at)
	if err != nil || ctx.Deployment == nil || ctx.Backup == nil || ctx.Deployment.ID != "before" || ctx.Backup.ID != "before" || len(ctx.Actions) != 1 || ctx.Actions[0].Actor != "operator-a" {
		t.Fatalf("%+v %v", ctx, err)
	}
	if err := d.RecordIncidentAction("shop", id, p.CreatedAt.Add(-time.Second), "acknowledged", "operator-a"); err == nil {
		t.Fatal("bound action to a newer project")
	}
	if err := d.RecordIncidentAction("shop", id, at, "unknown", "operator-a"); err == nil {
		t.Fatal("unknown operation")
	}
	if _, err := d.conn.Exec("DROP TABLE incident_actions"); err != nil {
		t.Fatal(err)
	}
	ctx, err = d.IncidentContextAt("shop", id, at)
	if err != nil || ctx.Actions != nil || ctx.Backup == nil {
		t.Fatal("legacy registry", ctx, err)
	}
}
