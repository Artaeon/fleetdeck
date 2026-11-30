#!/usr/bin/env bash
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted ]]
root=$(realpath "$1")
start=$(date +%s)
(cd "$root" && sha256sum -c checksums)
docker volume create recovered >/dev/null
docker run --rm -i --network none -v recovered:/data alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf tar -C /data -xf - < "$root/history.tar"
docker run -d --name restored --user 65532:65532 --read-only --cap-drop ALL --security-opt no-new-privileges \
    -p 127.0.0.1::8080 -v recovered:/data -v "$root/gatus.yaml:/config/config.yaml:ro" \
    twinproduction/gatus:v5.38.0@sha256:085ed63da963728965d00a3c78aa6167e3bf135218485b893201758e079e8415 >/dev/null
addr=$(docker port restored 8080/tcp)
expected=$(cat "$root/observed.txt")
for i in {1..45}; do
    if curl -fsS "http://$addr/api/v1/endpoints/statuses" | jq -e --arg stamp "$expected" '[.[]|select(.name=="Restore probe")|.results[] | select(.success==true and .timestamp==$stamp)] | length>0' >/dev/null; then
        echo "Recovered the exact source observation from $expected on a separate runner in $(( $(date +%s) - start )) seconds from archive verification."
        exit 0
    fi
    sleep 2
done
exit 1
