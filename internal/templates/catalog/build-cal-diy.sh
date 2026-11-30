#!/usr/bin/env bash
# Build a local Cal.diy lab image. Only pass the public application URL into the build.
set -euo pipefail
if [[ $# != 1 || ! $1 =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?$ ]]; then
    echo 'Usage: bash build-cal-diy.sh https://your-calendar-domain' >&2
    exit 2
fi
source_commit=ae027bb70e694e2d2c44569f398d6cbcee0389b1
node_digest=sha256:7c400d78797d8cbe3f6bb21d2227b86af4cd24b0014cc9f62ff989cc16de988e
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
git init -q "$scratch/source"
git -C "$scratch/source" fetch -q --depth=1 https://github.com/calcom/cal.diy.git "$source_commit"
git -C "$scratch/source" checkout -q --detach FETCH_HEAD
cd "$scratch/source"
[[ $(git rev-parse HEAD) == "$source_commit" ]]
echo '7b81e16c885ac4a80a63183d917a2ff59da468bc4af3f6be36eb43907b299dd9  Dockerfile' | sha256sum -c -
sed -e "s|node:22 AS|node:22@$node_digest AS|g" -e 's/npx turbo prune/npx --yes turbo@2.7.1 prune/' Dockerfile > "$scratch/Dockerfile"
docker buildx build --load --tag "fleetdeck-cal-diy-lab:$source_commit" --iidfile "$scratch/id" --file "$scratch/Dockerfile" \
    --build-arg NEXT_PUBLIC_WEBAPP_URL="$1" --build-arg CALCOM_TELEMETRY_DISABLED=1 \
    --build-arg DATABASE_URL=postgresql://build:build@localhost:5432/build .
id=$(cat "$scratch/id")
[[ $id =~ ^sha256:[a-f0-9]{64}$ ]]
echo "Local lab image built. Set CALDIY_REPOSITORY empty and CALDIY_SHA256=${id#sha256:} in the project .env."
