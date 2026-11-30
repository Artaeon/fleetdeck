package cmd

import (
	"testing"
	"time"
)

func TestIncidentEditionsUseCompletedLocalDatesAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 30, 9, 0, 0, 0, loc)
	for _, tc := range []struct {
		period string
		hours  time.Duration
	}{{"day", 23 * time.Hour}, {"week", 167 * time.Hour}} {
		from, until, err := incidentWindow(tc.period, now)
		if err != nil || until.Hour() != 0 || from.Hour() != 0 || until.Sub(from) != tc.hours {
			t.Fatal(tc, from, until, err)
		}
	}
}
