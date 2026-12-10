package monitor

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// Observe persists one host finding, changes to its evidence and its eventual
// recovery in the same recipient-bound outbox as availability alerts. Only the
// digest of private evidence is retained here. An empty digest means resolved.
func (am *AlertManager) Observe(kind, digest string, a Alert) error {
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.outbox == nil || len(am.providers) == 0 || kind == "" || a.Target == "" || a.Timestamp.IsZero() || (digest != "" && !validDestination(digest)) {
		return fmt.Errorf("invalid durable observation")
	}
	key := "incident/" + kind
	previous := am.states[key]
	if (previous == nil && digest == "") || (previous != nil && previous.ProbeIdentity == digest) {
		return nil
	}
	if previous != nil {
		a.Incident = previous.Incident
	}
	if digest == "" {
		delete(am.states, key)
	} else {
		if previous == nil {
			sum := sha256.Sum256([]byte(kind + "/" + digest + "/" + a.Timestamp.UTC().Format(time.RFC3339Nano)))
			a.Incident = fmt.Sprintf("FD-%x", sum[:6])
		}
		am.states[key] = &targetState{ProbeIdentity: digest, Incident: a.Incident}
	}
	count := len(am.outbox.state.Pending)
	am.send(a)
	if err := am.saveOutbox(); err != nil {
		if previous == nil {
			delete(am.states, key)
		} else {
			am.states[key] = previous
		}
		am.outbox.state.Pending = am.outbox.state.Pending[:count]
		return err
	}
	return nil
}

// PendingCount lets a one-shot service report an incomplete delivery even when
// the failed channel is safely queued for its next attempt.
func (am *AlertManager) PendingCount() int {
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.outbox == nil {
		return 0
	}
	return len(am.outbox.state.Pending)
}
