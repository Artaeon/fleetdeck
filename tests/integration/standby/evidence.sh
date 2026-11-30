# Sourced only by the disposable GitHub runner adapters.
hash(){ sha256sum | cut -d' ' -f1; }
item(){
    jq -nc --arg id "$1" --arg kind "$2" --argjson time "$3" --arg sha "$4" \
        '{id:$id,kind:$kind,confirmed_ms:$time,sha256:$sha}'
}
source_evidence(){
    local project=$1 probe=$2 manifest=$3 point=$4 outage=$5
    jq -sc --arg project "$project" --arg probe "$probe" --arg manifest "$manifest" --arg host "$(node)" \
        --argjson point "$point" --argjson outage "$outage" \
        '{project:$project,probe:$probe,manifest_sha256:$manifest,source_host:$host,checkpoint_ms:$point,outage_ms:$outage,expected:.}'
}
target_evidence(){
    local project=$1 probe=$2 manifest=$3 read_ms=$4 write_ms=$5 expected=$6 actual=$7
    jq -c --arg project "$project" --arg probe "$probe" --arg manifest "$manifest" --arg host "$(node)" \
        --argjson outage "$(jq -er .outage_ms "$base/$project-source.json")" --argjson read "$read_ms" --argjson write "$write_ms" --arg expected "$expected" --arg actual "$actual" \
        '{project:$project,probe:$probe,manifest_sha256:$manifest,standby_host:$host,outage_ms:$outage,read_ms:$read,write_ms:$write,
          write_expected_sha256:$expected,write_observed_sha256:$actual,observed:.}'
}
assessment(){
    local project=$1 target=$2 mode=$3 result="$RUNNER_TEMP/$1-$3.json"
    local args=(recovery assess "$project" --source "$base/$project-source.json" --restored "$target")
    if [[ $mode == intact ]]; then
        cli "${args[@]}" --record > "$result"
        cli recovery report "$project" | jq -e '.status=="passed"' >/dev/null
        # The same real observations must fail when both time budgets are too tight.
        local strict="$base/strict.toml" exceeded="$RUNNER_TEMP/$project-exceeded.json"
        sed -e 's/^rto="5m"$/rto="1ms"/' -e 's/^rpo="5m"$/rpo="1ms"/' "$base/config.toml" > "$strict"
        if "$RUNNER_TEMP/fleetdeck" --config "$strict" "${args[@]}" > "$exceeded"; then
            echo "Both one-millisecond budgets unexpectedly passed" >&2
            return 1
        fi
        jq -e '.status=="failed" and (.reasons|sort)==["rpo_exceeded","rto_exceeded"]' "$exceeded" >/dev/null
        chmod 644 "$exceeded"
    else
        if cli "${args[@]}" > "$result"; then echo "Unexpected successful negative control" >&2; return 1; fi
        jq -e '.status=="failed" and (.reasons|index("integrity_failed")!=null)' "$result" >/dev/null
    fi
    chmod 644 "$result"
    cat "$result"
}
