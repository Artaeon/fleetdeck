package securitywatch

import (
	"testing"
	"time"
)

func TestObservationHistoryIsBoundedAndDoesNotRepeatRetries(t *testing.T) {
	s := State{Version: 1}
	now := time.Now()
	for i := 0; i < ObservationLimit+44; i++ {
		r := Report{CheckedAt: now.Add(time.Duration(i) * time.Hour), Host: Check{Status: "unknown"}}
		s.Record(r)
		s.Record(r)
	}
	if len(s.History) != ObservationLimit || !s.History[0].CheckedAt.Equal(now.Add(44*time.Hour)) || s.History[ObservationLimit-1].Unknown != 1 {
		t.Fatal(s.History)
	}
}
