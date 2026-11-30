#!/usr/bin/env bash
# Smoke test a disposable installation and a second Compose project restored from cold copies.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_ENVIRONMENT:-} == github-hosted && $(id -u) == 0 ]]
recipe=$1
case "$recipe" in
    gatus) port=8080 ;;
    easyappointments) port=80 ;;
    uptime-kuma) port=3001 ;;
    *) exit 2 ;;
esac
base=$(mktemp -d)
name=pilot-$RANDOM
mkdir "$base/projects" "$base/backup"
chmod 755 "$base" "$base/projects"
cat > "$base/config.toml" <<CONFIG
[server]
base_path = "$base/projects"
[audit]
enabled = false
[backup]
auto_snapshot = false
CONFIG
"$FLEETDECK_BINARY" --config "$base/config.toml" create "$name" --domain "$name.example.test" --template "$recipe" --skip-github
cd "$base/projects/$name"
docker network create "fleetdeck-$name-edge" >/dev/null
compose() { docker compose -p "$project" "$@"; }
test_app() {
    local addr
    addr=$(compose port app "$port")
    [[ $addr == 127.0.0.1:* ]]
    case "$recipe" in
        gatus)
            for i in {1..30}; do
                if curl -fsS "http://$addr/api/v1/endpoints/statuses" | jq -e '[.[].results[]? | select(.success == true)] | length > 0' >/dev/null; then return; fi
                sleep 3
            done
            return 1 ;;
        easyappointments)
            curl -fsS "http://$addr/index.php/installation" >/dev/null
            compose exec -T mysql sh -ec 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --user="$MYSQL_USER" "$MYSQL_DATABASE" -Nse "SELECT COUNT(*) FROM ea_settings"' | grep -Eq "^[1-9][0-9]*$"
            ;;
        uptime-kuma)
            curl -fsS "http://$addr/" >/dev/null
            compose exec -T app node -e 'const fs=require("fs"); if(fs.statSync("/app/data/kuma.db").size===0)process.exit(1)'
            ;;
    esac
}
project="$name"
compose up -d --build --wait --wait-timeout 240
if [[ "$recipe" == easyappointments ]]; then compose exec -T app php index.php console install; fi
test_app
compose stop
helper=alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
mapfile -t volumes < <(compose config --volumes)
(( ${#volumes[@]} > 0 ))
for volume in "${volumes[@]}"; do
    docker run --rm --network none -v "${project}_$volume:/data:ro" "$helper" tar -C /data -cf - . > "$base/backup/$volume.tar"
done
compose down
project="$name-restore"
compose create --no-build
for volume in "${volumes[@]}"; do
    docker run -i --rm --network none -v "${project}_$volume:/data" "$helper" tar -C /data -xf - < "$base/backup/$volume.tar"
done
compose up -d --no-build --wait --wait-timeout 240
test_app
