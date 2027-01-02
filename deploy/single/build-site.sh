#!/usr/bin/env bash
# Build the website for glibc Linux x64 away from the target host.
set -euo pipefail
base=$(cd "$(dirname "$0")/../../.." && pwd)
out=${1:?provide a new output directory}
test ! -e "$out" || { echo 'Output already exists' >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/site"
mkdir "$tmp/kerynex-proto"
cp -R "$base/kerynex-proto/errors" "$tmp/kerynex-proto/"
cd "$base/kerynex-site"
cp -R app components content lib messages public scripts global.d.ts instrumentation.ts middleware.ts next.config.ts package.json pnpm-lock.yaml pnpm-workspace.yaml postcss.config.mjs source.config.ts tsconfig.json "$tmp/site/"
mkdir -p "$tmp/site/public/api-data"
(cd "$base/kerynex-proto/proto" && buf build --path api/v1 --path shared/v1 -o "$tmp/site/public/api-data/descriptor.json")
docker run --rm --platform linux/amd64 --user "$(id -u):$(id -g)" -e HOME=/tmp/kx-build --cpus 3 -v "$tmp:/build" -w /build/site \
  -e NEXT_TELEMETRY_DISABLED=1 -e CI=true -e NEXT_PRIVATE_BUILD_WORKER=1 \
  node:24-bookworm-slim sh -ec '
  export PATH="$HOME/tools/bin:$PATH"
  npm install -g --prefix "$HOME/tools" pnpm@10.18.3 --no-fund --no-audit
  pnpm install --frozen-lockfile
  pnpm gen:api-data
  pnpm check:docs
  pnpm gen:context
  pnpm gen:llms
  pnpm build
  cp -R public .next/standalone/
  cp -R .next/static .next/standalone/.next/
  test -s .next/standalone/server.js
'
cd - >/dev/null
cp -R "$tmp/site/.next/standalone" "$out"
# Required by the website unit's ReadWritePaths before the process starts.
mkdir -p "$out/.next/cache"
