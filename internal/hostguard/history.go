package hostguard

import (
	"fmt"
	"os"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
)

// Keep a bounded local timeline even when no delivery provider is configured.
// Full paths and addresses belong in private evidence, never in messages.
type change struct {
	At                                       time.Time `json:"at"`
	Digest                                   string    `json:"evidence_sha256"`
	Opened, Closed, Changed, Unknown, Banned int
	Examples                                 []string `json:"examples,omitempty"`
}

func Remember(path string, now time.Time, digest string, v Report) error {
	const limit = 2 << 20
	var rows []change
	if err := deliverystate.Read(path, &rows, limit); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot read private host history: %w", err)
	}
	if len(rows) > 0 && rows[len(rows)-1].Digest == digest {
		return nil
	}
	item := change{At: now, Digest: digest, Opened: len(v.Opened), Closed: len(v.Closed), Changed: len(v.Changed), Unknown: len(v.Unknown), Banned: v.Banned}
	for _, group := range []struct {
		name   string
		values []string
	}{{"incomplete", v.Unknown}, {"changed", v.Changed}, {"opened", v.Opened}, {"missing", v.Closed}} {
		for i, s := range group.values {
			if i >= 4 {
				break
			}
			if len(s) > 240 {
				s = s[:240] + "…"
			}
			item.Examples = append(item.Examples, group.name+" "+s)
		}
	}
	rows = append(rows, item)
	if len(rows) > 64 {
		rows = rows[len(rows)-64:]
	}
	return deliverystate.Write(path, rows, limit)
}
