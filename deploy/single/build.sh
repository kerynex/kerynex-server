#!/usr/bin/env bash
# Build a private release archive locally. No remote transport.
set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
out=${1:?provide a new archive path}
[[ $out == /* ]] || out="$PWD/$out"
[[ ! -e $out ]] || { echo 'Archive already exists' >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$dir/../.."
mkdir "$tmp/bin"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags="-s -w -X github.com/kerynex/kerynex-server/pkg/version.GitVersion=v0.1.0" \
    -o "$tmp/bin/" ./cmd/{admin,server,gateway,sync,worker}
"$dir/build-site.sh" "$tmp/site"
"$dir/build-runtime.sh" "$tmp/runtime"
tools=("$tmp/runtime/nats-server")
if [[ ${KERYNEX_RUSTFS:-0} == 1 ]]; then
    "$dir/build-storage.sh" "$tmp/runtime"
    tools+=("$tmp/runtime/age")
fi
python3 scripts/go-notices.py "$tmp/runtime/GO-NOTICES.txt" "$tmp/bin/"* "${tools[@]}"
"$dir/package.sh" "$tmp" "$out"
