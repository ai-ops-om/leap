#!/bin/sh
set -eu
project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$project_dir"
if [ ! -x frontend/node_modules/.bin/vite ]; then
  npm --prefix frontend ci --no-audit --no-fund
fi
node frontend/standalone/build.mjs
output_path=${OUTPUT:-./bin/leap}
mkdir -p "$(dirname -- "$output_path")"
CGO_ENABLED=0 go build -tags leap_local -mod=readonly -trimpath -ldflags="-s -w -X main.version=${VERSION:-dev}" -o "$output_path" ./cmd/leap
printf 'Built single-machine gateway: %s\n' "$output_path"
