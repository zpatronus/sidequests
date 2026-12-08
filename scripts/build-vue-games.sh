#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
if [ "${1:-}" != "--source-only" ]; then
  for game in onenight avalon; do
    (cd "internal/$game/frontend" && npm ci && npm run build)
  done
fi
# Bundle the inputs needed to rebuild the deployed Go server and its Vue clients.
# Use explicit paths so a local database, credentials, and Git metadata stay private.
for game in onenight avalon; do
  tar --exclude=node_modules --exclude=dist -czf "internal/$game/dist/source.tar.gz" \
    README.md go.mod go.sum main.go web internal scripts/build-vue-games.sh
done
