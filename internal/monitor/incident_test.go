package monitor

import (
	"testing"
	"time"
)

func TestObservationRestartRetryChangeRecovery(t *testing.T) {
	path := queuePath(t)
	a, b := &retryProvider{name: "a"}, &retryProvider{name: "b", fail: true}
	open := func() *AlertManager {
		q, e := NewDurableAlertManager([]AlertProvider{a, b}, 1, path)
		if e != nil {
			t.Fatal(e)
		}
		return q
	}
	now := time.Now()
	q := open()
	send := func(d string) {
		t.Helper()
		if err := q.Observe("host", d, Alert{Target: "node", Title: "safe", Timestamp: now}); err != nil {
			t.Fatal(err)
		}
		if err := q.RetryPending(now); err != nil {
			t.Fatal(err)
		}
	}
	send("")
	send(destinationHash("one"))
	q.Close()
	q = open()
	defer q.Close()
	send(destinationHash("one"))
	send(destinationHash("two"))
	send("")
	send("")
	if len(a.alerts) != 3 || len(b.alerts) != 1 {
		t.Fatal("suppression or retry")
	}
	b.fail = false
	for i := 1; i <= 3; i++ {
		if err := q.RetryPending(now.Add(time.Duration(i) * time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.alerts) != 4 || a.alerts[0].Incident == "" || b.alerts[3].Incident != a.alerts[0].Incident {
		t.Fatal("recovery lost ordering or identity")
	}
}
