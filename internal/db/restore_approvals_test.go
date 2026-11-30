package db

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRestoreApprovalExpiryAndConcurrentClaims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "approvals.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for id, expires := range map[string]int64{"expired": time.Now().Unix() - 1, "open": time.Now().Unix() + 300} {
		if err := d.CreateRestoreRequest(id, []byte("{}"), "binding", expires); err != nil {
			t.Fatal(err)
		}
	}
	if d.SignRestoreRequest("expired", "binding", "k1", "alice") == nil || d.ConsumeRestoreRequest("expired", "binding") == nil {
		t.Fatal("accepted expired request")
	}
	if err := d.SignRestoreRequest("open", "binding", "k1", "alice"); err != nil {
		t.Fatal(err)
	}
	if d.SignRestoreRequest("open", "binding", "k2", "alice") == nil {
		t.Fatal("accepted one owner twice")
	}
	if err := other.SignRestoreRequest("open", "binding", "k2", "bob"); err != nil {
		t.Fatal(err)
	}
	if d.ConsumeRestoreRequest("open", "other") == nil {
		t.Fatal("accepted different operation")
	}
	var wg sync.WaitGroup
	wins := make(chan bool, 2)
	for _, client := range []*DB{d, other} {
		wg.Go(func() { wins <- client.ConsumeRestoreRequest("open", "binding") == nil })
	}
	wg.Wait()
	close(wins)
	n := 0
	for win := range wins {
		if win {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("successful claims = %d", n)
	}
}
