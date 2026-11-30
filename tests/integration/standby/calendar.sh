#!/usr/bin/env bash
# Disposable application adapter for the two-VM recovery drill.
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted && -d ${RUNNER_TEMP:?} ]]
if [[ $(id -u) != 0 ]]; then
    exec sudo env RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" RUNNER_TEMP="$RUNNER_TEMP" bash "$0" "$@"
fi
umask 077
base=$RUNNER_TEMP/drill
mail=$RUNNER_TEMP/exchange
name=calendar-pilot
directory=$base/projects/$name
cli(){ "$RUNNER_TEMP/fleetdeck" --config "$base/config.toml" "$@"; }
compose(){ docker compose --project-directory "$directory" "$@"; }
now(){ date +%s%3N; }
node(){ sha256sum /proc/sys/kernel/random/boot_id | cut -d' ' -f1; }
api(){
    local resource=$1 addr
    shift
    addr=$(compose port app 80)
    [[ $addr == 127.0.0.1:* ]]
    curl -fsS --max-time 6 -H "Authorization: Bearer $(cat "$base/token")" -H 'Content-Type: application/json' "$@" "http://$addr/index.php/api/v1/$resource"
}
book(){
    local day=$1 note=$2 body
    body=$(jq -c --arg day "$day" --arg note "$note" '. + {start:($day+" 10:00:00"),end:($day+" 10:30:00"),notes:$note}' "$base/participants.json")
    api appointments -X POST -d "$body" | jq -er .id
}
read_booking(){
    api "appointments/$1" | jq -ceS '{id,customerId,serviceId,providerId,start,end,notes} | select(all(.[]; . != null))'
}

here=$(cd "$(dirname "$0")" && pwd)
case "$1" in
    prepare|snapshot|stage|fence|recover)
        # shellcheck source=tests/integration/standby/evidence.sh
        source "$here/evidence.sh" ;;
esac
kuma(){ bash "$here/kuma.sh" "$@"; }

case "$1" in
prepare)
    mkdir -p "$base/projects" "$base/backups" "$mail"
    cat > "$base/config.toml" <<CONF
[server]
base_path="$base/projects"
[audit]
enabled=false
[backup]
base_path="$base/backups"
auto_snapshot=false
[recovery]
directory="$base/recovery"
[recovery.projects.calendar-pilot]
owner="booking-ops"
probe="booking"
rto="5m"
rpo="5m"
max_age="192h"
[recovery.projects.status-pilot]
owner="status-ops"
probe="status-page"
rto="5m"
rpo="5m"
max_age="192h"
uploads=true
CONF
    cli create "$name" --domain calendar.example.test --template easyappointments --skip-github
    # Start the isolated upgrade drill at the preceding release. The catalog CI
    # exercises the current template separately.
    sed -i 's|alextselegidis/easyappointments:1.6.1@sha256:6d3a927dc16db11827018bcbc708e6ee7d4be7f577e5d0967e90a1b08b71e2e0|alextselegidis/easyappointments:1.6.0@sha256:ab35b8872d5d3328fa3afb641a89a75f3c6f96f3fb98d6d6d3447fff9d357fa1|' "$directory/docker-compose.yml"
    compose config --images | grep -Fq 'alextselegidis/easyappointments:1.6.0@sha256:ab35b8872d5d3328fa3afb641a89a75f3c6f96f3fb98d6d6d3447fff9d357fa1'
    compose pull --quiet
    docker network create --label io.fleetdeck.edge=true "fleetdeck-$name-edge" >/dev/null
    docker run -d --name drill-proxy --read-only --cap-drop ALL --security-opt no-new-privileges \
        --label io.fleetdeck.proxy=true traefik:v3.7.17@sha256:30ff62491aacdb862ceb8c9edcf2627da638d7deafdd4b6dab32fe34f8aa3e90 \
        --entrypoints.web.address=:8080 >/dev/null
    kuma prepare
    ;;
snapshot)
    kuma seed
    compose up -d --wait --wait-timeout 200
    compose exec -T app php index.php console install >/dev/null
    openssl rand -hex 24 > "$base/token"
    # Expand the database credentials inside the disposable database container.
    # shellcheck disable=SC2016
    compose exec -T mysql sh -ec 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --user="$MYSQL_USER" "$MYSQL_DATABASE"' <<SQL
DELETE FROM ea_settings WHERE name='api_token';
INSERT INTO ea_settings (name,value) VALUES ('api_token','$(cat "$base/token")');
SQL
    jq -n --argjson customer "$(api customers | jq -er '.[0].id')" --argjson service "$(api services | jq -er '.[0].id')" \
        --argjson provider "$(api providers | jq -er '.[0].id')" '{customerId:$customer,serviceId:$service,providerId:$provider}' > "$base/participants.json"
    saved=$(book 2031-02-10 "Cross-host recovery")
    read_booking "$saved" > "$base/expected.json"
    now > "$base/confirmed"
    kuma snapshot
    compose stop app
    now > "$base/checkpoint"
    cli backup create "$name"
    snapshots=("$base/backups/$name/"*/manifest.json)
    [[ ${#snapshots[@]} == 1 && -f ${snapshots[0]} ]]
    id=$(basename "$(dirname "${snapshots[0]}")")
    cli backup verify "$name" "$id"
    printf '%s\n' "$id" > "$base/id"
    sha256sum "${snapshots[0]}" | cut -d' ' -f1 > "$base/digest"
    compose up -d --wait --wait-timeout 200
    tar -C "$base" -cf - "backups/$name/$id" "backups/status-pilot/$(cat "$base/kuma/id")" kuma/{password,checkpoint,digest,id} token expected.json participants.json id digest checkpoint | \
        age --encrypt --recipients-file "$mail/recipient.txt" > "$RUNNER_TEMP/snapshot.age"
    cp "$base/id" "$RUNNER_TEMP/backup-id"
    cp "$base/digest" "$RUNNER_TEMP/manifest-digest"
    chmod 644 "$RUNNER_TEMP"/{backup-id,manifest-digest,snapshot.age}
    ;;
fence)
    [[ $(jq -er .manifest "$mail/ready.json") == "$(cat "$base/digest")" ]]
    [[ $(jq -er .standby "$mail/ready.json") != "$(node)" ]]
    later=$(book 2031-02-11 "Confirmed after the recovery point")
    read_booking "$later" > "$base/later.json"
    later_confirmed=$(now)
    kuma fence
    addr=$(compose port app 80)
    mapfile -t containers < <(compose ps -q)
    [[ ${#containers[@]} == 2 ]]
    docker update --restart=no "${containers[@]}" >/dev/null
    outage=$(now)
    docker kill "${containers[@]}" >/dev/null
    [[ -z $(compose ps --status running -q) ]]
    if curl -s --max-time 2 -o /dev/null "http://$addr/"; then exit 1; fi
    { item saved record "$(cat "$base/confirmed")" "$(hash < "$base/expected.json")"
      item later record "$later_confirmed" "$(hash < "$base/later.json")"; } | \
        source_evidence "$name" booking "$(cat "$base/digest")" "$(cat "$base/checkpoint")" "$outage" > "$base/source.json"
    jq -n --slurpfile calendar "$base/source.json" --slurpfile kuma "$base/kuma/source.json" --arg primary "$(node)" --arg manifest "$(cat "$base/digest")" --argjson outage "$outage" --argjson later "$later" \
        '{primary:$primary,manifest:$manifest,outage_ms:$outage,later:$later,calendar_source:$calendar[0],kuma_source:$kuma[0]}' > "$RUNNER_TEMP/outage.json"
    chmod 644 "$RUNNER_TEMP/outage.json"
    ;;
stage)
    # The workflow extracts the encrypted fixture as the unprivileged runner.
    kuma stage
    incoming=$RUNNER_TEMP/incoming
    id=$(cat "$incoming/id")
    [[ $id =~ ^[0-9a-f-]{36}$ ]]
    mkdir -p "$base/backups/$name"
    cp -a "$incoming/backups/$name/$id" "$base/backups/$name/"
    cp "$incoming"/{token,expected.json,participants.json,id,digest,checkpoint} "$base/"
    cli backup register "$name" "$id" --manifest-sha256 "$(cat "$base/digest")"
    [[ -z $(compose ps --all -q) ]]
    jq -n --arg standby "$(node)" --arg manifest "$(cat "$base/digest")" '{standby:$standby,manifest:$manifest}' > "$RUNNER_TEMP/ready.json"
    chmod 644 "$RUNNER_TEMP/ready.json"
    ;;
recover)
    event=$mail/outage.json
    [[ $(jq -er .primary "$event") != "$(node)" && $(jq -er .manifest "$event") == "$(cat "$base/digest")" ]]
    outage=$(jq -er .outage_ms "$event")
    later=$(jq -er .later "$event")
    saved=$(jq -er .id "$base/expected.json")
    checkpoint=$(cat "$base/checkpoint")
    start=$(now)
    (( checkpoint <= outage && outage <= start ))
    cli backup restore "$name" "$(cat "$base/id")" --force
    for _ in {1..60}; do
        if api appointments | jq -e 'select(type=="array")' > "$base/recovered-list.json"; then break; fi
        sleep 1
    done
    jq -e 'type=="array"' "$base/recovered-list.json" >/dev/null
    observe_booking(){
        local id=$1
        if jq -e --argjson id "$id" 'any(.[]; .id==$id)' "$base/recovered-list.json" >/dev/null; then
            read_booking "$id" | hash
        else
            echo missing
        fi
    }
    saved_digest=$(observe_booking "$saved")
    later_digest=$(observe_booking "$later")
    readable=$(now)
    note="Standby booking $(openssl rand -hex 8)"
    new=$(book 2031-02-12 "$note")
    observed_note=$(read_booking "$new" | jq -er .notes)
    writable=$(now)
    jq -e '.calendar_source' "$event" > "$base/$name-source.json"
    jq -nc --arg saved "$saved_digest" --arg later "$later_digest" '{saved:$saved,later:$later}' | \
        target_evidence "$name" booking "$(cat "$base/digest")" "$readable" "$writable" \
            "$(printf '%s' "$note" | hash)" "$(printf '%s' "$observed_note" | hash)" > "$base/calendar-target.json"
    assessment "$name" "$base/calendar-target.json" intact
    jq -e '.acknowledged_missing_after_point==1' "$RUNNER_TEMP/$name-intact.json" >/dev/null
    api "appointments/$saved" -X DELETE >/dev/null
    api appointments | jq -e 'select(type=="array")' > "$base/recovered-list.json"
    damaged_digest=$(observe_booking "$saved")
    jq --arg digest "$damaged_digest" '.observed.saved=$digest' "$base/calendar-target.json" > "$base/calendar-damaged.json"
    assessment "$name" "$base/calendar-damaged.json" missing-record
    jq -e '.missing_records_before_point==1 and .missing_uploads_before_point==0' "$RUNNER_TEMP/$name-missing-record.json" >/dev/null
    kuma recover
    jq -n --argjson readable "$((readable-outage))" --argjson writable "$((writable-outage))" \
        --argjson restore "$((readable-start))" --argjson handoff "$((start-outage))" --argjson age "$((outage-checkpoint))" \
        '{readable_after_outage_ms:$readable,write_verified_after_outage_ms:$writable,restore_to_read_ms:$restore,
          handoff_ms:$handoff,recovery_point_age_ms:$age,confirmed_before_snapshot_recovered:1,confirmed_after_snapshot_missing:1}' | tee "$RUNNER_TEMP/drill-result.json"
    chmod 644 "$RUNNER_TEMP/drill-result.json"
    ;;
restore-offsite|apply-candidate|check-candidate|start-previous|check-previous|cleanup)
    # This fixed adapter is installed only on the disposable standby. Incoming
    # data can select only this fixture, snapshot, migration and image pair.
    work=$(cat)
    candidate='alextselegidis/easyappointments@sha256:6d3a927dc16db11827018bcbc708e6ee7d4be7f577e5d0967e90a1b08b71e2e0'
    migration=$(cat /etc/fleetdeck-rehearsal/migration.php)
    jq -e --arg id "$(cat "$base/id")" --arg manifest "sha256:$(cat "$base/digest")" --arg image "$candidate" --arg migration "$migration" '
        .project=="calendar-pilot" and .job.target.id=="target-example" and
        .backup_id==$id and .backup_manifest_sha256==$manifest and
        .job.target.expected_current_release_id=="calendar-1.6.0" and .job.release_id=="calendar-1.6.1" and
        .job.images==[{component:"app",reference:$image}] and .migration_service=="app" and
        .migration_entrypoint=="/usr/local/bin/php" and .migration_args==["-r",$migration]' <<< "$work" >/dev/null
    candidate_compose(){ compose -f "$directory/docker-compose.yml" -f "$base/candidate.yml" "$@"; }
    case "$1" in
        restore-offsite)
            [[ $(sha256sum "$base/backups/$name/$(cat "$base/id")/manifest.json" | cut -d' ' -f1) == "$(cat "$base/digest")" ]]
            # Remove the first recovery's entire disposable runtime before restoring again.
            compose down --volumes
            cli backup restore "$name" "$(cat "$base/id")" --force
            [[ $(read_booking "$(jq -r .id "$base/expected.json")") == "$(cat "$base/expected.json")" ]]
            ;;
        apply-candidate)
            printf 'services:\n  app:\n    image: %s\n' "$candidate" > "$base/candidate.yml"
            candidate_compose run --rm --no-deps --entrypoint /usr/local/bin/php app -r "$migration"
            candidate_compose up -d --no-deps --wait --wait-timeout 180 app
            ;;
        check-candidate)
            [[ $(docker inspect -f '{{.Image}}' "$(compose ps -q app)") == "$(docker image inspect -f '{{.Id}}' "$candidate")" ]]
            [[ $(read_booking "$(jq -r .id "$base/expected.json")") == "$(cat "$base/expected.json")" ]]
            entry=$(book 2031-02-13 'Candidate writes after migration')
            read_booking "$entry" > "$base/candidate-booking.json"
            ;;
        start-previous)
            compose up -d --no-deps --wait --wait-timeout 180 app
            ;;
        check-previous)
            previous='alextselegidis/easyappointments:1.6.0@sha256:ab35b8872d5d3328fa3afb641a89a75f3c6f96f3fb98d6d6d3447fff9d357fa1'
            [[ $(docker inspect -f '{{.Image}}' "$(compose ps -q app)") == "$(docker image inspect -f '{{.Id}}' "$previous")" ]]
            [[ $(read_booking "$(jq -r .id "$base/candidate-booking.json")") == "$(cat "$base/candidate-booking.json")" ]]
            entry=$(book 2031-02-14 'Previous release still writes')
            read_booking "$entry" | jq -e '.notes=="Previous release still writes"' >/dev/null
            ;;
        cleanup)
            compose down --volumes
            rm -f "$base/candidate-booking.json" "$base/candidate.yml"
            ;;
    esac
    ;;
*) exit 2 ;;
esac
