#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
name=leap
image=leap:local
case "${1:-up}" in
  build)
    arch=$(docker --context kiri version --format '{{.Server.Arch}}')
    case "$arch" in amd64|arm64) ;; *) printf 'Unsupported Kiri architecture: %s\n' "$arch" >&2; exit 1;; esac
    GOOS=linux GOARCH="$arch" OUTPUT="./bin/leap-linux-$arch" ./scripts/build.sh
    docker --context kiri buildx build --builder kiri-build --load --platform "linux/$arch" -f deploy/standalone/Dockerfile -t "$image" .
    ;;
  up)
    if docker --context kiri container inspect "$name" >/dev/null 2>&1; then
      docker --context kiri start "$name" >/dev/null
    else
      docker --context kiri run -d --name "$name" --restart unless-stopped \
        -p 127.0.0.1:18080:8080 -p 127.0.0.1:18081:80 -p 127.0.0.1:18443:443 \
        -v leap-data:/data "$image" --data-dir /data >/dev/null
    fi
    curl --retry 10 --retry-delay 1 --retry-all-errors -fsS http://127.0.0.1:18080/api/status
    printf '管理后台 http://127.0.0.1:18080/\n'
    ;;
  update)
    # Keep the old container until the replacement answers on the same volume.
    old="$name-previous-$$"
    docker --context kiri image inspect "$image" >/dev/null
    if [ "$(docker --context kiri inspect --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$name")" != "leap-data" ]; then
      echo 'Unexpected data mount. No changes made.' >&2
      exit 1
    fi
    docker --context kiri stop "$name" >/dev/null
    if ! docker --context kiri rename "$name" "$old"; then
      docker --context kiri start "$name" >/dev/null
      exit 1
    fi
    if ./scripts/standalone-kiri.sh up && curl -fsS http://127.0.0.1:18080/bundle/console.js >/dev/null; then
      docker --context kiri rm "$old" >/dev/null
    else
      docker --context kiri stop "$name" >/dev/null 2>&1 || true
      docker --context kiri rename "$name" "$name-failed-$$" 2>/dev/null || true
      docker --context kiri rename "$old" "$name"
      docker --context kiri start "$name" >/dev/null
      exit 1
    fi
    ;;
  open)
    url=http://127.0.0.1:18080/
    if code=$(docker --context kiri exec "$name" cat /data/setup-code 2>/dev/null); then
      url="${url}#setup=${code}"
    fi
    open "$url"
    ;;
  stop) docker --context kiri stop "$name" ;;
  code) docker --context kiri exec "$name" cat /data/setup-code ;;
  *) printf 'Usage: %s [build|up|update|open|stop|code]\n' "$0" >&2; exit 2 ;;
esac
