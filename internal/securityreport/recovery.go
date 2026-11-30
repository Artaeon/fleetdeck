package securityreport

import (
	"fmt"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/recovery"
)

func recoverySummary(results []recovery.Result, de bool) string {
	passed := 0
	for _, v := range results {
		if v.Status == "passed" {
			passed++
		}
	}
	return fmt.Sprintf(words(de, "Recovery objectives met: %d/%d projects", "Wiederherstellungsziele erfüllt: %d/%d Projekte"), passed, len(results))
}
func recoveryTimings(v recovery.Result, de bool) string {
	measured := func(value *int64) string {
		if value == nil {
			return words(de, "unverified", "ungeprüft")
		}
		return (time.Duration(*value) * time.Millisecond).String()
	}
	return fmt.Sprintf("RTO %s / %s    RPO %s / %s", measured(v.RTO), v.Objective.RTO, measured(v.RPO), v.Objective.RPO)
}
