#!/usr/bin/env bash
# Smoke test a disposable installation and a second Compose project restored from cold copies.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && ${RUNNER_ENVIRONMENT:-} == github-hosted && $(id -u) == 0 ]]
fixtures=$(cd "$(dirname "$0")" && pwd)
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
base_path = "$base/native-backups"
auto_snapshot = false
CONFIG
"$FLEETDECK_BINARY" --config "$base/config.toml" create "$name" --domain "$name.example.test" --template "$recipe" --skip-github
cd "$base/projects/$name"
docker network create --label io.fleetdeck.edge=true "fleetdeck-$name-edge" >/dev/null
if [[ "$recipe" == easyappointments ]]; then
    # FleetDeck attaches its trusted proxy during native startup. This fixture has no public ports.
    docker run -d --name "$name-proxy" --label io.fleetdeck.proxy=true --read-only --cap-drop ALL \
        --security-opt no-new-privileges traefik:v3.7.17@sha256:30ff62491aacdb862ceb8c9edcf2627da638d7deafdd4b6dab32fe34f8aa3e90 \
        --entrypoints.web.address=:8080 >/dev/null
fi
compose() { docker compose -p "$project" "$@"; }
test_app() {
    local addr
    addr=$(compose port app "$port")
    [[ $addr == 127.0.0.1:* ]]
    case "$recipe" in
        gatus)
            wait_for_probe "$addr" true
            curl -fsS "http://$addr/api/v1/endpoints/statuses" | jq -e '[.[] | select(.name=="Restore probe") | .results[] | select(.success==false)] | length>0' >/dev/null ;;
        easyappointments)
            curl -fsS "http://$addr/index.php/installation" >/dev/null
            booking_api "$addr" "/appointments/$(cat "$base/booking")" | jq -e '.notes=="FleetDeck restoration fixture"' >/dev/null
            ;;
        uptime-kuma)
            curl -fsS "http://$addr/" >/dev/null
            kuma check < "$fixtures/kuma-monitor.cjs"
            ;;
    esac
}
wait_for_probe() {
    local addr=$1 expected=$2
    for i in {1..40}; do
        if curl -fsS "http://$addr/api/v1/endpoints/statuses" | jq -e --argjson expected "$expected" '[.[]|select(.name=="Restore probe")|.results|sort_by(.timestamp)|last|select(.success==$expected)]|length>0' >/dev/null; then return 0; fi
        sleep 2
    done
    return 1
}
booking_api() {
    local addr=$1 resource=$2
    shift 2
    curl -fsS -H "Authorization: Bearer $fixture_password" -H 'Content-Type: application/json' "$@" "http://$addr/index.php/api/v1$resource"
}
kuma() {
    compose exec -T -e FIXTURE_PASSWORD="$fixture_password" -e FIXTURE_OPERATION="$1" app node -
}
fixture_password=$(openssl rand -hex 24)
project="$name"
cp docker-compose.yml "$base/current.yaml"
case "$recipe" in
    gatus)
        docker run -d --name "$name-probe" --network "fleetdeck-$name-edge" --network-alias probe busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec sh -c 'mkdir /www; exec httpd -f -p 8081 -h /www' >/dev/null
        cat >>gatus.yaml <<'CHECK'
  - name: Restore probe
    url: http://probe:8081/status
    interval: 5s
    conditions: ["[STATUS] == 200"]
CHECK
        cp Dockerfile "$base/current.Dockerfile"
        sed -i 's/v5.38.0@sha256:[a-f0-9]*/v5.37.0@sha256:094eb186e55235db367e90e9d56140e5897b7044c41de23cde4cc18e6da1242e/' Dockerfile ;;
    easyappointments) sed -i 's/1.6.1@sha256:[a-f0-9]*/1.6.0@sha256:ab35b8872d5d3328fa3afb641a89a75f3c6f96f3fb98d6d6d3447fff9d357fa1/' docker-compose.yml ;;
    uptime-kuma) sed -i 's/2.5.12-rootless@sha256:[a-f0-9]*/2.5.11-rootless@sha256:d213a1d2b6a7d7c00afbcb936b53f585afea3e1620432b3a161b68bfffa13dac/' docker-compose.yml ;;
esac
compose up -d --build --wait --wait-timeout 240
if [[ "$recipe" == easyappointments ]]; then
    compose exec -T app php index.php console install
    compose exec -T mysql sh -ec 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --user="$MYSQL_USER" "$MYSQL_DATABASE"' <<SQL
DELETE FROM ea_settings WHERE name='api_token';
INSERT INTO ea_settings (name, value) VALUES ('api_token','$fixture_password');
SQL
    addr=$(compose port app "$port")
    customer=$(booking_api "$addr" /customers | jq -er '.[0].id')
    service=$(booking_api "$addr" /services | jq -er '.[0].id')
    provider=$(booking_api "$addr" /providers | jq -er '.[0].id')
    payload=$(jq -n --argjson c "$customer" --argjson s "$service" --argjson p "$provider" '{customerId:$c,serviceId:$s,providerId:$p,start:"2031-02-10 10:00:00",end:"2031-02-10 10:30:00",notes:"FleetDeck restoration fixture"}')
    booking_api "$addr" /appointments -X POST -d "$payload" | jq -er .id > "$base/booking"
elif [[ "$recipe" == gatus ]]; then
    addr=$(compose port app "$port")
    wait_for_probe "$addr" false
    docker exec "$name-probe" sh -c 'echo healthy > /www/status'
elif [[ "$recipe" == uptime-kuma ]]; then
    kuma create < "$fixtures/kuma-monitor.cjs"
fi
test_app
cp "$base/current.yaml" docker-compose.yml
if [[ "$recipe" == gatus ]]; then cp "$base/current.Dockerfile" Dockerfile; fi
compose up -d --build --wait --wait-timeout 240
if [[ "$recipe" == easyappointments ]]; then compose exec -T app php index.php console migrate; fi
test_app
if [[ "$recipe" == easyappointments ]]; then
    # Use the public FleetDeck commands on this disposable installation.
    # Keep its generated credentials, dump and private manifest on this runner.
    cli() { "$FLEETDECK_BINARY" --config "$base/config.toml" "$@"; }
    addr=$(compose port app "$port")
    id=$(cat "$base/booking")
    booking_fields='{id,customerId,serviceId,providerId,start,end,notes}'
    expected=$(booking_api "$addr" "/appointments/$id" | jq -ceS "$booking_fields | select(all(.[]; . != null))")
    marker=$(openssl rand -hex 16)
    compose exec -T app sh -ec 'printf %s "$1" > /var/www/html/storage/fleetdeck-drill.txt' sh "$marker"
    compose stop app
    cli backup create "$name"
    manifests=("$base/native-backups/$name/"*/manifest.json)
    [[ ${#manifests[@]} == 1 && -f ${manifests[0]} ]]
    manifest=${manifests[0]}
    backup_id=$(basename "$(dirname "$manifest")")
    jq -e '.version == "2" and all(.components[]; .checksum | test("^[0-9a-f]{64}$"))
           and ([.components[] | select(.type=="database" and .name=="mysql (MySQL)")] | length==1)
           and ([.components[] | select(.type=="volume")] | length==1)' "$manifest" >/dev/null
    cli backup verify "$name" "$backup_id"
    compose up -d --wait --wait-timeout 180
    addr=$(compose port app "$port")
    later_payload=$(jq '.start="2031-02-11 10:00:00" | .end="2031-02-11 10:30:00" | .notes="After snapshot"' <<<"$payload")
    later_id=$(booking_api "$addr" /appointments -X POST -d "$later_payload" | jq -er .id)
    [[ $id != "$later_id" ]]
    booking_api "$addr" "/appointments/$later_id" | jq -e '.notes=="After snapshot"' >/dev/null

    started=$SECONDS
    compose down --volumes
    for volume in appointment-storage db-data; do
        if docker volume inspect "${name}_$volume" >/dev/null 2>&1; then exit 1; fi
    done
    cli backup restore "$name" "$backup_id" --force
    addr=$(compose port app "$port")
    [[ $addr == 127.0.0.1:* ]]
    for attempt in {1..60}; do
        if actual=$(booking_api "$addr" "/appointments/$id" | jq -ceS "$booking_fields"); then break; fi
        sleep 1
    done
    [[ $actual == "$expected" ]]
    booking_api "$addr" /appointments | jq -e --argjson later "$later_id" 'all(.[]; .id!=$later)' >/dev/null
    [[ $(compose exec -T app cat /var/www/html/storage/fleetdeck-drill.txt) == "$marker" ]]
    mkdir -p "$RECOVERY_FIXTURE"
    printf 'Native FleetDeck restore recovered the original booking and storage marker in %s seconds from simulated volume loss. The confirmed post-backup booking was absent. Scope: one disposable runner with cached images.\n' "$(( SECONDS - started ))" | tee "$RECOVERY_FIXTURE/calendar-summary.txt"
fi
if [[ "$recipe" == gatus ]]; then
    mkdir -p "$RECOVERY_FIXTURE"
    cp gatus.yaml "$RECOVERY_FIXTURE/gatus.yaml"
    addr=$(compose port app "$port")
    curl -fsS "http://$addr/api/v1/endpoints/statuses" | jq -er '[.[]|select(.name=="Restore probe")|.results[]|select(.success==true)|.timestamp]|max' > "$RECOVERY_FIXTURE/observed.txt"
fi
compose stop
helper=alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
mapfile -t volumes < <(compose config --volumes)
(( ${#volumes[@]} > 0 ))
for volume in "${volumes[@]}"; do
    docker run --rm --network none -v "${project}_$volume:/data:ro" "$helper" tar -C /data -cf - . > "$base/backup/$volume.tar"
done
if [[ "$recipe" == gatus ]]; then
    cp "$base/backup/history.tar" "$RECOVERY_FIXTURE/history.tar"
    (cd "$RECOVERY_FIXTURE" && sha256sum history.tar gatus.yaml observed.txt > checksums)
fi
compose down
project="$name-restore"
compose create --no-build
for volume in "${volumes[@]}"; do
    docker run -i --rm --network none -v "${project}_$volume:/data" "$helper" tar -C /data -xf - < "$base/backup/$volume.tar"
done
compose up -d --no-build --wait --wait-timeout 240
test_app
if [[ "$recipe" == easyappointments ]]; then
    addr=$(compose port app "$port")
    id=$(cat "$base/booking")
    booking_api "$addr" "/appointments/$id" -X DELETE >/dev/null
    booking_api "$addr" /appointments | jq -e --argjson id "$id" 'all(.[]; .id!=$id)' >/dev/null
fi
