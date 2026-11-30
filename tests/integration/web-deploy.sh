#!/usr/bin/env bash
# Exercise the public dashboard API against a temporary Git remote and real Docker.
set -euo pipefail
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted ]]
base=$(mktemp -d)
name=web-verify-$RANDOM
origin=http://127.0.0.1:18763
token=$(openssl rand -hex 32)
export FLEETDECK_API_TOKEN=$token
mkdir "$base/projects"
cat > "$base/fleet.toml" <<CONFIG
[server]
base_path="$base/projects"
[audit]
enabled=false
CONFIG
"$FLEETDECK_BINARY" --config "$base/fleet.toml" dashboard --addr 127.0.0.1:18763 >"$base/dashboard.log" 2>&1 &
server=$!
trap 'kill "$server" 2>/dev/null || true' EXIT
api(){ curl -fsS -H "Authorization: Bearer $token" -H 'Content-Type: application/json' "$@"; }
for i in {1..60}; do if curl -fsS "$origin/healthz" >/dev/null; then break; fi; sleep 1; done
api -X POST "$origin/api/projects" -d "{\"name\":\"$name\",\"domain\":\"fixture.example.test\"}" >/dev/null
git init -q --bare -b main "$base/remote.git"
git init -q -b main "$base/source"
cd "$base/source"
git config user.email fixture@example.invalid
git config user.name Fixture
cat > Dockerfile <<'DOCKER'
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
COPY version /version
CMD ["sleep","3600"]
DOCKER
cat > docker-compose.yml <<'YAML'
services:
  app:
    build: .
    image: web-verify:fixture
    healthcheck:
      test: ["CMD-SHELL", "grep -qx ready /version"]
      interval: 1s
      timeout: 2s
      retries: 1
YAML
echo broken > version
git add .
git commit -qm first
git remote add origin "$base/remote.git"
git push -qu origin HEAD
# Import into the directory registered via the normal dashboard form.
dest="$base/projects/$name"
rm -- "$dest/Dockerfile" "$dest/docker-compose.yml"
git -C "$dest" init -q -b main
git -C "$dest" remote add origin "$base/remote.git"
git -C "$dest" fetch -q origin
git -C "$dest" checkout -q -B main origin/main
git -C "$dest" branch --set-upstream-to=origin/main main
deploy(){
    local sha result
    sha=$(git rev-parse HEAD)
    api -X POST "$origin/api/projects/$name/deploy" >/dev/null
    for i in {1..90}; do
        result=$(api "$origin/api/projects/$name/deployments" | jq -r --arg sha "$sha" '.[] | select(.commit_sha==$sha and .status!="deploying") | .status' | head -1)
        if [[ -n "$result" ]]; then
            if [[ "$result" != "$1" ]]; then api "$origin/api/projects/$name/deployments" | jq '.[0]';return 1;fi
            return
        fi
        sleep 1
    done
    api "$origin/api/projects/$name/deployments" | jq '.[0]'
    return 1
}
deploy failed
echo ready >version;git commit -qam ready;git push -q origin HEAD
deploy success
old=$(api "$origin/api/projects/$name" | jq -er '.last_verified_runtime.images.app')
echo regressed >version;git commit -qam regression;git push -q origin HEAD
deploy failed
api "$origin/api/projects/$name" | jq -e --arg old "$old" '.status=="running" and .last_verified_runtime.outcome=="runtime_restored" and .last_verified_runtime.images.app==$old'
id=$(docker compose --project-directory "$dest" ps -q app)
[[ $(docker inspect --format '{{.Image}}' "$id") == "$old" ]]
[[ $(docker inspect --format '{{.State.Health.Status}}' "$id") == healthy ]]
