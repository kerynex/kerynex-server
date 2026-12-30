#!/usr/bin/env bash
# Build Linux x64 binaries locally. Keep compilers off the deployment host.
set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
out=${1:?new runtime directory}
[[ ! -e $out ]] || exit 1
mkdir -p "$out"
out=$(cd "$out" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
pg=postgresql-16.16.tar.bz2
redis='redis-7.2.17.tar.gz'
curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 "https://ftp.postgresql.org/pub/source/v16.16/$pg" -o "$pg"
curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 "https://download.redis.io/releases/$redis" -o "$redis"
shasum -a 256 -c <<CHECKSUMS
9d5cd8633043b75740d5d59749c6b7365e6aeb53c47098b1a5e80bb18f87881a  $pg
07c679c013fd82513299733bddf91999bbbc830351ec9ea985a533b09a595d76  $redis
CHECKSUMS
nats=github.com/nats-io/nats-server/v2@v2.14.7
GOWORK=off go mod download "$nats"
(
    cd "$(go env GOMODCACHE)/$nats"
    GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -o "$out/nats-server" .
    cp LICENSE "$out/NATS-LICENSE"
)
# The compiler image targets glibc 2.31. Do not copy its system libraries.
docker build --platform linux/amd64 -t kerynex-build-pg:local - <"$dir/runtime.Dockerfile"
docker run --rm --platform linux/amd64 --network none --user "$(id -u):$(id -g)" \
    -v "$tmp:/src:ro" -v "$out:/out" kerynex-build-pg:local sh -ec '
    cd /tmp
    tar -xjf /src/postgresql-16.16.tar.bz2
    cd postgresql-16.16
    ./configure --prefix=/opt/kerynex/runtime/pgsql --without-readline --without-icu --disable-nls CFLAGS="-O2 -fno-omit-frame-pointer"
    make -s -j6
    make -s install-strip DESTDIR=/tmp/install
    cp -R /tmp/install/opt/kerynex/runtime/pgsql /out/
    cp COPYRIGHT /out/pgsql/COPYRIGHT
    cd /tmp
    tar -xzf /src/redis-7.2.17.tar.gz
    cd redis-7.2.17
    make -s -j4 MALLOC=libc OPTIMIZATION=-O2 redis-server
    strip src/redis-server
    cp src/redis-server /out/
    cp COPYING /out/REDIS-LICENSE
'
