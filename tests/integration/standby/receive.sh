#!/usr/bin/env bash
# Observe only artifacts published by the same workflow run and attempt.
set -euo pipefail
kind=$1
dest=$RUNNER_TEMP/exchange
mkdir -p "$dest"
artifact="drill-$kind-$GITHUB_RUN_ATTEMPT"
for _ in {1..120}; do
    if gh run download "$GITHUB_RUN_ID" --repo "$GITHUB_REPOSITORY" --name "$artifact" --dir "$dest" >/dev/null 2>&1; then
        exit 0
    fi
    sleep 4
done
echo "Timed out waiting for $kind in this drill" >&2
exit 1
