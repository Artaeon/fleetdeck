package cmd

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

func TestStagingRolloutStopsBeforeNextHostWhenCanaryDegrades(t *testing.T) {
	p := rolloutPlan{ObservationSeconds: 10, Nodes: []rolloutNode{{Host: "a"}, {Host: "b"}, {Host: "c"}}}
	var applied []string
	apply := func(_ context.Context, n rolloutNode) error { applied = append(applied, n.Host); return nil }
	count := 0
	check := func(_ context.Context, n rolloutNode) error {
		count++
		if count == 4 && n.Host == "a" {
			return errors.New("canary degraded")
		}
		return nil
	}
	wait := func(context.Context, time.Duration) error { return nil }
	if p.run(t.Context(), apply, check, wait, io.Discard) == nil || !slices.Equal(applied, []string{"a", "b"}) {
		t.Fatal(applied, count)
	}
}
