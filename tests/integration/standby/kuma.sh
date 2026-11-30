#!/usr/bin/env bash
# Called as root only on the two disposable GitHub-hosted drill VMs.
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted && -d ${RUNNER_TEMP:?} && $(id -u) == 0 ]]
umask 077
here=$(cd "$(dirname "$0")" && pwd)
base=$RUNNER_TEMP/drill
name=status-pilot
k=$base/kuma
project_dir=$base/projects/$name
cli(){ "$RUNNER_TEMP/fleetdeck" --config "$base/config.toml" "$@"; }
compose(){ docker compose --project-directory "$project_dir" "$@"; }
now(){ date +%s%3N; }
node(){ sha256sum /proc/sys/kernel/random/boot_id | cut -d' ' -f1; }
# shellcheck source=tests/integration/standby/evidence.sh
source "$here/evidence.sh"
probe(){ compose exec -T -e FIXTURE_OPERATION="$1" -e FIXTURE_PASSWORD="$(cat "$k/password")" app node - < "$here/kuma.cjs"; }
case "$1" in
prepare)
    mkdir -p "$k"
    cli create "$name" --domain status.example.test --template uptime-kuma --skip-github
    docker network create --label io.fleetdeck.edge=true "fleetdeck-$name-edge" >/dev/null
    compose pull --quiet
    ;;
seed)
    openssl rand -hex 24 > "$k/password"
    compose up -d --wait --wait-timeout 180
    probe seed > "$k/original"
    now > "$k/confirmed"
    ;;
snapshot)
    compose stop app
    now > "$k/checkpoint"
    cli backup create "$name"
    manifests=("$base/backups/$name/"*/manifest.json)
    [[ ${#manifests[@]} == 1 && -f ${manifests[0]} ]]
    basename "$(dirname "${manifests[0]}")" > "$k/id"
    sha256sum "${manifests[0]}" | cut -d' ' -f1 > "$k/digest"
    cli backup verify "$name" "$(cat "$k/id")"
    compose up -d --wait --wait-timeout 180
    ;;
stage)
    incoming=$RUNNER_TEMP/incoming
    cp "$incoming/kuma/"{password,checkpoint,digest,id} "$k/"
    id=$(cat "$k/id")
    [[ $id =~ ^[0-9a-f-]{36}$ ]]
    mkdir -p "$base/backups/$name"
    cp -a "$incoming/backups/$name/$id" "$base/backups/$name/"
    cli backup register "$name" "$id" --manifest-sha256 "$(cat "$k/digest")"
    [[ -z $(compose ps --all -q) ]]
    ;;
fence)
    addr=$(compose port app 3001)
    [[ $addr == 127.0.0.1:* ]]
    curl -fsS --max-time 4 "http://$addr/" >/dev/null
    docker update --restart=no "$(compose ps -q app)" >/dev/null
    outage=$(now)
    compose kill app
    [[ -z $(compose ps --status running -q) ]]
    if curl -s --max-time 2 -o /dev/null "http://$addr/"; then exit 1; fi
    { item page record "$(cat "$k/confirmed")" "$(jq -er .page "$k/original")"
      item logo upload "$(cat "$k/confirmed")" "$(jq -er .logo "$k/original")"; } | \
        source_evidence "$name" status-page "$(cat "$k/digest")" "$(cat "$k/checkpoint")" "$outage" > "$k/source.json"
    ;;
recover)
    jq -e '.kuma_source' "$RUNNER_TEMP/exchange/outage.json" > "$base/$name-source.json"
    cli backup restore "$name" "$(cat "$k/id")" --force
    for _ in {1..30}; do if probe read > "$k/read"; then break; fi; sleep 1; done
    jq -e '.page and .logo' "$k/read" >/dev/null
    readable=$(now)
    probe write > "$k/write"
    writable=$(now)
    make_target(){
        jq -c '{page,logo}' "$1" | target_evidence "$name" status-page "$(cat "$k/digest")" "$readable" "$writable" \
            "$(jq -er .expected "$k/write")" "$(jq -er .actual "$k/write")"
    }
    make_target "$k/read" > "$k/target.json"
    assessment "$name" "$k/target.json" intact
    path=$(jq -er .path "$k/read")
    [[ $path =~ ^/upload/logo[0-9]+\.png$ ]]
    compose exec -T app mv "/app/data$path" "/app/data$path.withheld"
    probe read > "$k/negative"
    jq -e '.logo=="missing"' "$k/negative" >/dev/null
    make_target "$k/negative" > "$k/damaged.json"
    assessment "$name" "$k/damaged.json" missing-upload
    jq -e '.missing_uploads_before_point==1 and .missing_records_before_point==0' "$RUNNER_TEMP/$name-missing-upload.json" >/dev/null
    ;;
*) exit 2 ;;
esac
