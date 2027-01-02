#!/usr/bin/env bash
# Add a local store to a managed, PostgreSQL-only, media-disabled host.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
export PATH=/opt/kerynex/runtime/pgsql/bin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
source ./storage.sh
source ./rollback-storage.sh
die() { echo "$*" >&2; exit 1; }

# Ignore formatting and whole comment lines only. Preserve directive order,
# arguments, inline comments, quoted strings and all request paths.
canonical_vhost() {
    LC_ALL=C sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e '/^#/d' -e '/^$/d' "$1"
}

check_vhost() {
    local live=$1 baseline=$2
    [[ -f $live && ! -L $live && -f $baseline && ! -L $baseline ]] || die 'Missing managed virtual host or baseline'
    if cmp -s "$live" "$baseline"; then return; fi
    KERYNEX_RUSTFS=0 ./render.sh "$tmp/disabled" "$site"
    canonical_vhost "$tmp/disabled/nginx.conf" >"$tmp/expected"
    canonical_vhost "$live" >"$tmp/observed"
    cmp -s "$tmp/expected" "$tmp/observed" || die 'Review unmanaged changes in the dedicated virtual host'
    echo 'Matched reviewed media-disabled site template'
}

merge_existing() {
    local old=$1 vhost=$2
    grep -Eq '^media: *\{enabled: false\} *$' "$old" || die 'Expected disabled media'
    if grep -Eq '^minio:|^ *dev_fixed_code: *[^" ]' "$old"; then die 'Unexpected storage or auth settings'; fi
    [[ $(grep -c '^media:' "$old") == 1 ]] || exit 1
    sed '/^media:/d' "$old" >"$tmp/new.yaml"
    printf '\n' >>"$tmp/new.yaml"
    cat "$tmp/config/rustfs.yaml" >>"$tmp/new.yaml"
    grep -Fq "server_name $site;" "$vhost" || die 'Unexpected site'
    [[ $(grep -c '^[[:space:]]*server_name ' "$vhost") == 2 ]] || exit 1
    [[ $(grep -Fc 'location = /api.v1.AuthService/GetClientConfig {' "$vhost") == 1 ]] || exit 1
    grep -Fq 'Kerynex-Disabled-Features "verification, media, push"' "$vhost" || die 'Review current feature flags'
    if grep -Eq 'kerynex-media|MediaService|kerynex_large' "$vhost"; then die 'Existing media routes'; fi
    cat rustfs.maps.in >"$tmp/new.conf"
    # Keep custom routing, ACME and all other feature flags.
    sed -n '/# BEGIN MEDIA/,/# END MEDIA/p' nginx.conf.in >"$tmp/media.routes"
    cat rustfs.conf.in >>"$tmp/media.routes"
    awk -v routes="$tmp/media.routes" '
      /location = \/api.v1.AuthService\/GetClientConfig \{/ {
        while ((getline line < routes)>0) print line
        close(routes)
      }
      {sub(/verification, media, push/,"verification, push");print}
    ' "$vhost" >>"$tmp/new.conf"
}

[[ $# == 2 && ( $1 == --check || $1 == --apply || $1 == --preview || $1 == --rollback ) ]] || die 'Usage: upgrade-storage.sh --check|--apply|--rollback SITE'
site=$2
export KERYNEX_RUSTFS=1
[[ -z ${KERYNEX_SMTP_YAML:-} ]] || die 'Do not change mail settings during the storage migration'
if [[ $1 == --preview ]]; then
    # Only consumes private local fixtures. No host commands.
    tmp=${KERYNEX_PREVIEW_DIR:?new private directory}
    [[ $tmp == /* ]]
    mkdir -m 0700 "$tmp"
    ./render.sh "$tmp/config" "$site"
    baseline="${KERYNEX_EXISTING_DIR:?}/nginx.original"
    if [[ ! -e $baseline && ! -L $baseline ]]; then
        baseline="$tmp/no-baseline"
        : >"$baseline"
    fi
    check_vhost "$KERYNEX_EXISTING_DIR/nginx.conf" "$baseline"
    merge_existing "$KERYNEX_EXISTING_DIR/server.yaml" "$KERYNEX_EXISTING_DIR/nginx.conf"
    exit 0
fi
[[ $EUID == 0 && $(uname -sm) == 'Linux x86_64' && -f /etc/kerynex/single-host.install ]] || exit 1
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
./render.sh "$tmp/config" "$site"
./units.sh "$tmp/units"
old=/opt/kerynex/storage-upgrade
vhost=/etc/nginx/conf.d/kerynex.conf
if [[ -f /etc/kerynex/nginx.placeholder ]]; then vhost=/etc/nginx/conf.d/zz-kerynex-tls.conf; fi
pg=(runuser -u kxpg --)
query() { (cd / && "${pg[@]}" "$(command -v psql)" -XAtq -h /run/kxpg -d kerynex -v ON_ERROR_STOP=1 -c "$1"); }
if [[ $1 != --check ]]; then
    exec 9>/run/kerynex-snapshot.lock
    flock -n 9 || die 'Another backup or storage change is in progress'
fi
if [[ $1 == --rollback ]]; then
    check_receipt
    [[ -f $old/complete && ! -L $vhost && ! -L $ops && ! -L $storage_ops ]]
    [[ $(id -u kxstore) == "$(cat "$old/uid")" ]]
    [[ -z $(find "$storage_ops" -mindepth 1 ! -name monitor.sh ! -name backup.sh ! -name snapshot.sh -print -quit) ]]
    sha256sum --quiet -c "$old/installed.sha256" || die 'Installed files changed. Review manually.'
    rollback_storage
    exit 0
fi
[[ ! -e $old && ! -L $old ]] || die 'An upgrade receipt already exists'
(cd runtime && sha256sum -c --quiet SHA256SUMS)
check_storage
for f in rustfs age AGE-LICENSE RUSTFS-LICENSE; do
    [[ -f runtime/$f && ! -e /opt/kerynex/runtime/$f && ! -L /opt/kerynex/runtime/$f ]]
done
bin/server --help >/dev/null
for name in pg server redis nats sync gateway worker site; do systemctl is-active --quiet "kerynex-$name"; done
[[ $(awk '/MemAvailable:/{print int($2/1024)}' /proc/meminfo) -ge 900 ]] || die 'Need 900 MiB available before adding storage'
[[ $(df -Pm / | awk 'END{print $4}') -ge 20480 ]] || die 'Need 20 GiB free'
[[ ! -e /etc/kerynex/server.local.yaml && ! -L /etc/kerynex/server.yaml && ! -L /opt/kerynex/bin/server ]]
[[ -f $vhost && ! -L $vhost && -f /etc/kerynex/nginx.original && ! -L /etc/kerynex/nginx.original ]]
cp -p "$vhost" "$tmp/live.conf"
cp -p /etc/kerynex/nginx.original "$tmp/live.original"
check_vhost "$tmp/live.conf" "$tmp/live.original"
cp -p /etc/kerynex/server.yaml "$tmp/live.yaml"
merge_existing "$tmp/live.yaml" "$tmp/live.conf"
[[ $(query 'SELECT message_backend,update_backend FROM storage_backends') == 'postgres|postgres' ]]
[[ $(query 'SELECT version FROM schema_migrations WHERE NOT dirty AND to_regclass($$public.message_sequences$$) IS NOT NULL') =~ ^[123456789]$ ]]
[[ $(query 'SELECT count(*) FROM files') == 0 ]] || die 'Existing files require a separate migration'
[[ $(query "SELECT pg_database_size('kerynex')") -lt 4294967296 ]]
command -v pg_dump >/dev/null
command -v pg_restore >/dev/null
command -v userdel >/dev/null
nginx -T >"$tmp/nginx" 2>&1
grep -Fxq "# configuration file $vhost:" "$tmp/nginx"
awk -f ./check-nginx.awk ./rustfs.maps.in "$tmp/nginx"
echo 'Managed single-host upgrade preflight passed'
[[ $1 == --apply ]] || exit 0

mkdir -m 0700 "$old"
cp -p "$tmp/live.yaml" "$old/server.yaml"
cp -p "$tmp/live.conf" "$old/nginx.conf"
cp -p "$tmp/live.original" "$old/nginx.original"
cp -p /opt/kerynex/bin/server "$old/server"
install -m 0644 "$tmp/new.conf" "$old/new.conf"
install -m 0600 "$tmp/new.yaml" "$old/new.yaml"
printf '%s\n' "$site" >"$old/site"
printf '%s\n' "$vhost" >"$old/vhost"
(cd "$old" && sha256sum site vhost server server.yaml nginx.conf nginx.original new.conf new.yaml > originals.sha256)
echo "Private rollback receipt: $old"
on_exit() {
    local rc=$?
    trap - EXIT
    if ((rc)); then
        echo 'Upgrade interrupted. Reverting owned changes.' >&2
        rollback_storage
    fi
    rm -rf -- "$tmp"
    exit "$rc"
}
trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
if [[ ! -d $ops ]]; then touch "$old/created-ops"; fi
install -m 0755 runtime/{age,rustfs} /opt/kerynex/runtime/
install -m 0644 runtime/{AGE,RUSTFS}-LICENSE /opt/kerynex/runtime/
install_storage "$old"
cmp -s "$old/server.yaml" /etc/kerynex/server.yaml || die 'Server settings changed during upgrade'
cmp -s "$old/server" /opt/kerynex/bin/server || die 'Server executable changed during upgrade'
touch "$old/switching"
systemctl stop kerynex-server
(cd / && "${pg[@]}" "$(command -v pg_dump)" -h /run/kxpg -Fc -d kerynex) >"$old/database.dump"
pg_restore -l "$old/database.dump" >/dev/null
install -m 0640 -g kxapp "$old/new.yaml" /etc/kerynex/server.yaml
install -m 0755 bin/server /opt/kerynex/bin/server
(cd / && runuser -u kxapp -- /opt/kerynex/bin/server --config /etc/kerynex/server.yaml --migrate-postgres)
systemctl start kerynex-server
wait_api
[[ ! -L $vhost && ! -L /etc/kerynex/nginx.original ]]
cmp -s "$old/nginx.conf" "$vhost" || die 'Virtual host changed during upgrade'
cmp -s "$old/nginx.original" /etc/kerynex/nginx.original || die 'Managed baseline changed during upgrade'
touch "$old/published"
replace_file "$old/new.conf" "$vhost"
nginx -t
systemctl reload nginx
sleep 1
./smoke.sh "$site"
install -m 0600 "$tmp/new.conf" /etc/kerynex/nginx.original
enable_storage
sha256sum "$vhost" /etc/kerynex/{nginx.original,server.yaml,rustfs.env} /opt/kerynex/bin/server \
    /opt/kerynex/runtime/{age,rustfs,AGE-LICENSE,RUSTFS-LICENSE} "$storage_ops"/*.sh \
    /etc/systemd/system/kerynex-{rustfs.service,monitor.timer,monitor.service,backup.timer,backup.service} >"$old/installed.sha256"
touch "$old/complete"
echo 'Storage migration completed'
