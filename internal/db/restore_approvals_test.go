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
	if d.SignRestoreRequest("expired", "binding", "k1", "alice", "sig-A") == nil || d.ConsumeRestoreRequest("expired", "binding") == nil {
		t.Fatal("accepted expired request")
	}
	if err := d.SignRestoreRequest("open", "binding", "k1", "alice", "sig-A"); err != nil {
		t.Fatal(err)
	}
	if d.SignRestoreRequest("open", "binding", "k2", "alice", "sig-A") == nil {
		t.Fatal("accepted one owner twice")
	}
	if err := other.SignRestoreRequest("open", "binding", "k2", "bob", "sig-B"); err != nil {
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
	status, err := other.RestoreApprovalStatus("open")
	if err != nil || status.State != "consumed" || len(status.Signers) != 2 || status.Signers[1].SignedAt == nil || *status.Signers[1].Signature != "sig-B" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	expired, err := d.RestoreApprovalStatus("expired")
	if err != nil || expired.State != "expired" || len(expired.Signers) != 0 {
		t.Fatalf("expired status=%+v err=%v", expired, err)
	}
	if n != 1 {
		t.Fatalf("successful claims = %d", n)
	}
}
