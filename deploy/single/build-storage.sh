#!/usr/bin/env bash
# Fetch on the build machine only. The target host stays offline.
set -euo pipefail
out=$(cd "${1:?runtime directory}" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
release=https://github.com/rustfs/rustfs/releases/download/1.1.0
curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 "$release/rustfs-linux-x86_64-musl-v1.1.0.zip" -o rustfs.zip
echo '13774255d281bd54e0b8d44c63dc9e6923b64fe347eedfd23a2177733a108018  rustfs.zip' | shasum -a 256 -c -
unzip -p rustfs.zip rustfs >"$out/rustfs"
chmod 0755 "$out/rustfs"
[[ $(file "$out/rustfs") == *"ELF 64-bit"*"x86-64"* ]]
curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 https://raw.githubusercontent.com/rustfs/rustfs/1.1.0/LICENSE -o "$out/RUSTFS-LICENSE"
echo '8ef87773cd6df917c9cf75bdb3075d92b78ad4cdf8e51d6c98030292442524d8  RUSTFS-LICENSE' | (cd "$out" && shasum -a 256 -c -)
export GOWORK=off
go mod download filippo.io/age@v1.4.0
cd "$(go env GOMODCACHE)/filippo.io/age@v1.4.0"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -o "$out/age" ./cmd/age
cp LICENSE "$out/AGE-LICENSE"
