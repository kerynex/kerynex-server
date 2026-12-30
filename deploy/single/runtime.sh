#!/usr/bin/env bash
# Validate and install isolated database and messaging tools. No package manager.
set -euo pipefail
cd "$(dirname "$0")"
export PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
die() { echo "$*" >&2; exit 1; }
[[ $# == 1 && ( $1 == --check || $1 == --install ) ]] || die 'Usage: runtime.sh --check|--install'
[[ $(uname -sm) == 'Linux x86_64' ]] || die 'Linux x86-64 required'
target=/opt/kerynex/runtime
node_path=$(command -v node)
[[ $("$node_path" -p process.versions.node) == 24.* ]] || die 'Requires existing Node.js 24'
check_runtime() {
    local root=$1 pg
    pg="$root/pgsql/bin"
    (cd "$root" && sha256sum -c --quiet SHA256SUMS)
    for exe in postgres pg_isready psql initdb; do
        [[ $(LD_LIBRARY_PATH="$root/pgsql/lib" "$pg/$exe" --version) == *" 16.16" ]] || die "Unexpected PostgreSQL executable: $exe"
    done
    [[ $("$root/redis-server" --version) == *"v=7.2.17 "* ]] || die 'Unexpected Redis version'
    [[ $("$root/nats-server" -v) == *"v2.14.7" ]] || die 'Unexpected NATS version'
}
check_runtime "$PWD/runtime"
echo 'Verified PostgreSQL 16.16, Redis 7.2.17 and NATS Server 2.14.7'
[[ $1 == --install ]] || exit 0
[[ $EUID == 0 && -d /opt/kerynex && ! -L /opt/kerynex ]] || die 'Run via install.sh --apply'
[[ ! -e $target && ! -L $target ]] || die "Refusing to overwrite $target"
stage=$(mktemp -d /opt/kerynex/.runtime.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
cp -a runtime/. "$stage/"
chown -hR root:root "$stage"
chmod -R u=rwX,go=rX "$stage"
ln -s "$node_path" "$stage/node"
check_runtime "$stage"
mv -T "$stage" "$target"
trap - EXIT
"$target/pgsql/bin/psql" --version >/dev/null
