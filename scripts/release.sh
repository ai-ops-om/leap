#!/bin/sh
# Build both release targets from one UI bundle, including when cross-compiling.
set -eu
cd "$(dirname "$0")/.."
version=${VERSION:-dev}
case "$version" in
  ''|*[!a-zA-Z0-9._+-]*) echo "Invalid version" >&2; exit 1 ;;
esac
if [ ! -x frontend/node_modules/.bin/vite ]; then
  npm --prefix frontend ci --no-audit --no-fund
fi
npm --prefix frontend run build
mkdir -p dist
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags leap_local -mod=readonly -trimpath \
    -ldflags="-s -w -X main.version=$version" -o "dist/leap-linux-$arch" ./cmd/leap
done
cd dist
if command -v sha256sum >/dev/null; then
  sha256sum leap-linux-amd64 leap-linux-arm64 > SHA256SUMS
else
  shasum -a 256 leap-linux-amd64 leap-linux-arm64 > SHA256SUMS
fi
cat SHA256SUMS
