package notify

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/monitor"
)

// Example passes synthetic evidence through the normal relay without opening
// a journal, loading credentials or contacting a destination.
func Example(scenario, lang string, at time.Time) *monitor.Alert {
	fp := "SHA256:" + strings.Repeat("A", 43)
	p := &AccessPolicy{Language: lang, Timezone: "UTC", location: time.UTC}
	e := JournalEntry{UID: "0", Identifier: "sshd", Realtime: strconv.FormatInt(at.UnixMicro(), 10), Message: "Accepted publickey for service from 192.0.2.3 port 1234 ssh2: ED25519 " + fp}
	switch scenario {
	case "ssh":
	case "monitoring":
		raw, _ := json.Marshal(AccessPolicy{Language: lang, Timezone: "UTC", Profiles: []AccessProfile{{Account: "service", Fingerprint: fp, Purpose: "monitoring", Sources: []string{"192.0.2.3"}}}})
		var err error
		p, err = parseAccessPolicy(raw)
		if err != nil {
			return nil
		}
	case "restore":
		e.Identifier = "fleetdeck-audit"
		e.Message = `{"action":"backup.restore","success":false}`
	default:
		return nil
	}
	return summarizeWithPolicy([]JournalEntry{e}, "Demo", lang, map[string]int64{}, p)
}
