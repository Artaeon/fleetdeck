#!/usr/bin/env bash
# The workflow transfers only these two files, between VMs of this run.
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted ]]
umask 077
cat > "$RUNNER_TEMP/request.tmp"
mv "$RUNNER_TEMP/request.tmp" "$RUNNER_TEMP/request.json"
for _ in {1..190}; do
    if [[ -s "$RUNNER_TEMP/exchange/receipt.json" ]]; then
        cat "$RUNNER_TEMP/exchange/receipt.json"
        exit 0
    fi
    sleep 4
done
exit 1
