#!/usr/bin/env bash
# Local regression tests only. Never use a live configuration or service.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
unset KERYNEX_SMTP_YAML KERYNEX_S3_YAML KERYNEX_S3_ENDPOINT KERYNEX_MEDIA_BASE_URL KERYNEX_OSS_YAML KERYNEX_RUSTFS
site=chat.example.org
export KERYNEX_EXISTING_DIR=$tmp/fixture
./render.sh "$KERYNEX_EXISTING_DIR" "$site"
preview() {
    KERYNEX_PREVIEW_DIR="$tmp/$1" ./upgrade-storage.sh --preview "$site"
}
deny() {
    if "$@" >/dev/null 2>&1; then echo "Unexpected success: $*" >&2; exit 1; fi
}
conf=$KERYNEX_EXISTING_DIR/nginx.conf
saved=$KERYNEX_EXISTING_DIR/nginx.original
cp "$conf" "$saved"
preview exact
echo '# old managed release' >"$saved"
printf '\n   # a local comment\n' >>"$conf"
preview reviewed
grep -Fq 'limit_conn kerynex_large 2;' "$tmp/reviewed/new.conf"
grep -Fq 'Kerynex-Disabled-Features "verification, push"' "$tmp/reviewed/new.conf"
grep -Fq '/.well-known/acme-challenge/' "$tmp/reviewed/new.conf"
grep -Fq 'ContactService/' "$tmp/reviewed/new.conf"
grep -Fq 'MediaService/' "$tmp/reviewed/new.conf"
grep -Fq 'managed_avatars: true' "$tmp/reviewed/new.yaml"
sed 's/127.0.0.1:8080/127.0.0.1:8089/g' "$conf" >"$tmp/edited"
mv "$tmp/edited" "$conf"
deny preview changed
mv "$conf" "$tmp/real"
ln -s "$tmp/real" "$conf"
deny preview symlink
source ./storage.sh
ops=$tmp/ops
storage_ops=$ops/storage
check_ops
mkdir "$ops"
echo keep >"$ops/existing"
if [[ $EUID == 0 && $(uname -s) == Linux ]]; then
    install_ops
    [[ $(stat -c %a "$ops") == 700 && $(cat "$ops/existing") == keep ]]
    deny check_ops
    mv "$storage_ops" "$tmp/taken"
    ln -s "$tmp/taken" "$storage_ops"
    deny check_ops
    unlink "$storage_ops"
    chmod 0770 "$ops"
    deny check_ops
fi
KERYNEX_RUSTFS=1 KERYNEX_BACKUP_REQUIRED=1 ./units.sh "$tmp/required"
KERYNEX_RUSTFS=1 KERYNEX_BACKUP_REQUIRED=0 ./units.sh "$tmp/optional"
grep -Fxq 'Environment=KERYNEX_BACKUP_REQUIRED=1' "$tmp/required/kerynex-monitor.service"
grep -Fxq 'Environment=KERYNEX_BACKUP_REQUIRED=0' "$tmp/optional/kerynex-monitor.service"
grep -F 'ExecStartPost=' "$tmp/required/kerynex-pg.service" | grep -Fq 'pg_isready'
grep -F 'ExecStartPost=' "$tmp/required/kerynex-rustfs.service" | grep -Fq '127.0.0.1:9000/health'
grep -F 'After=' "$tmp/required/kerynex-server.service" | grep -Fq 'kerynex-rustfs.service'
grep -Fxq 'EnvironmentFile=-/etc/kerynex/backup.env' "$tmp/required/kerynex-monitor.service"
for spec in sync:8081 server:8080 gateway:8444 worker:8082; do
    unit="$tmp/required/kerynex-${spec%:*}.service"
    grep -F 'ExecStartPost=' "$unit" | grep -Fq "127.0.0.1:${spec#*:}/healthz"
    if [[ $spec != sync:* ]]; then
        grep -F 'After=' "$unit" | grep -Fq 'kerynex-sync.service'
    fi
    if grep -F 'Wants=' "$unit" | grep -Fq 'kerynex-sync.service'; then exit 1; fi
done
deny env KERYNEX_RUSTFS=1 KERYNEX_BACKUP_REQUIRED=invalid ./units.sh "$tmp/invalid"
echo 'Upgrade fixture checks passed'
