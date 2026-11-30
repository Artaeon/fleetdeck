package securityreport

import (
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/recovery"
	"time"
)

func recoveryTimings(v recovery.Result, de bool) string {
	measured := func(value *int64) string {
		if value == nil {
			return words(de, "unverified", "ungeprüft")
		}
		return (time.Duration(*value) * time.Millisecond).String()
	}
	return fmt.Sprintf("RTO %s / %s    RPO %s / %s", measured(v.RTO), v.Objective.RTO, measured(v.RPO), v.Objective.RPO)
}
