package templates

import (
	_ "embed"
	"strings"
)

//go:embed catalog/gatus.Dockerfile
var gatusBuild string

//go:embed catalog/gatus-config.yaml
var gatusConfig string

//go:embed catalog/gatus.yaml
var gatusCompose string

//go:embed catalog/easyappointments.yaml
var appointmentsCompose string

//go:embed catalog/uptime-kuma.yaml
var kumaCompose string

//go:embed catalog/build-cal-diy.sh
var calendarBuild string

//go:embed catalog/cal-diy-lab.yaml
var calendarCompose string

func init() {
	apps := []Template{
		{Name: "gatus", Description: "Gatus status monitoring with persistent SQLite history", Dockerfile: gatusBuild, Files: map[string]string{"gatus.yaml": gatusConfig}, Compose: gatusCompose, Stage: "pilot", Upstream: "https://github.com/TwiN/gatus", Port: 8080},
		{Name: "easyappointments", Description: "Easy!Appointments scheduling with private MySQL", Compose: appointmentsCompose, Stage: "pilot", Upstream: "https://github.com/alextselegidis/easyappointments", Port: 80, EnvTemplate: "DB_PASSWORD=__FLEETDECK_SECRET_DB__\nDB_ROOT_PASSWORD=__FLEETDECK_SECRET_ROOT__\n"},
		{Name: "uptime-kuma", Description: "Rootless Uptime Kuma monitoring and status pages", Compose: kumaCompose, Stage: "pilot", Upstream: "https://github.com/louislam/uptime-kuma", Port: 3001},
		{Name: "cal-diy-lab", Description: "Personal Cal.diy lab. Requires a reviewed application image digest.", Compose: calendarCompose, Files: map[string]string{"build-cal-diy.sh": calendarBuild}, Stage: "lab", Upstream: "https://github.com/calcom/cal.diy", Port: 3000, EnvTemplate: "CALDIY_REPOSITORY=\nCALDIY_SHA256=\nDB_PASSWORD=__FLEETDECK_SECRET_DB__\nAUTH_SECRET=__FLEETDECK_SECRET_AUTH__\nENCRYPTION_KEY=__FLEETDECK_SECRET_ENCRYPTION__\n"},
	}
	for i := range apps {
		apps[i].GitIgnore = ".env\n.env.*\n"
		apps[i].Workflow = strings.Replace(SharedWorkflow, "run: docker compose -f docker-compose.yml build",
			"env:\n          DB_PASSWORD: build-fixture\n          DB_ROOT_PASSWORD: build-fixture-root\n          AUTH_SECRET: build-fixture-auth\n          ENCRYPTION_KEY: build-fixture-key\n          CALDIY_REPOSITORY: fixture/calendar\n          CALDIY_SHA256: '"+strings.Repeat("0", 64)+"'\n        run: |\n          docker compose config --quiet\n          docker compose build", 1)
		Register(&apps[i])
	}
}
