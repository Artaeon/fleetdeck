#!/usr/bin/env bash
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted && $(id -u) == 0 ]]
base=$(mktemp -d)
mkdir "$base/projects"
chmod 755 "$base" "$base/projects"
cat > "$base/fleetdeck.toml" <<CONFIG
[server]
base_path="$base/projects"
[audit]
enabled=false
CONFIG
"$FLEETDECK_BINARY" --config "$base/fleetdeck.toml" create lab-calendar --domain calendar.example.test --template cal-diy-lab --skip-github
cd "$base/projects/lab-calendar"
image=$(docker image inspect --format '{{.Id}}' fleetdeck-cal-diy-lab:ae027bb70e694e2d2c44569f398d6cbcee0389b1)
[[ $image =~ ^sha256:[a-f0-9]{64}$ ]]
export CALDIY_SHA256=${image#sha256:}
docker network create fleetdeck-lab-calendar-edge >/dev/null
if ! docker compose up -d --wait --wait-timeout 400; then
    docker compose ps --all --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.ExitCode}}'
    exit 1
fi
addr=$(docker compose port app 3000)
[[ $addr == 127.0.0.1:* ]]
code=$(curl -sSo /dev/null -w '%{http_code}' --max-time 10 -H 'Host: calendar.example.test' "http://$addr/auth/login")
[[ $code == 2?? || $code == 3?? ]]
docker compose exec -T postgres psql -U calendar -d calendar -At -c "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='public'" | grep -Eq '^[1-9][0-9]+$'
