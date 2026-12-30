#!/usr/bin/env bash
# First installation only. Offline runtimes, existing Nginx and one TLS certificate.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
die() { echo "$*" >&2; exit 1; }
[[ $# == 2 && ( $1 == --check || $1 == --apply ) ]] || die 'Usage: install.sh --check|--apply SITE_FQDN'
mode=$1; site=$2
[[ $EUID == 0 && $(uname -sm) == 'Linux x86_64' ]] || die 'Requires a Linux x86-64 host and root privileges'
export PATH="/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
for tool in nginx openssl node systemctl useradd runuser curl ss sha256sum cmp getent awk grep sed stat find mktemp; do
    command -v "$tool" >/dev/null || die "Missing dependency: $tool"
done
[[ $(node -p process.versions.node) == 24.* ]] || die 'Node.js 24 required'
./runtime.sh --check
[[ -d /run/systemd/system && -d /etc/nginx/conf.d ]] || die 'Requires systemd and nginx/conf.d'
systemctl is-active --quiet nginx || die 'Existing nginx must be active'
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
./render.sh "$tmp/config" "$site"
./units.sh "$tmp/units"
source ./storage.sh
if [[ ${KERYNEX_RUSTFS:-0} == 1 ]]; then check_storage; fi
nginx -T >"$tmp/nginx" 2>&1 || die 'Existing Nginx configuration is invalid'
grep -Fq 'conf.d/*.conf' "$tmp/nginx" || die 'Expected conf.d/*.conf include'
conf=/etc/nginx/conf.d/kerynex.conf
placeholder=/etc/nginx/conf.d/zz-kerynex-tls.conf
if [[ -e $placeholder || -L $placeholder ]]; then
    [[ -f $placeholder && ! -L $placeholder && -d /var/lib/kerynex-acme ]] || die 'Invalid TLS placeholder'
    cmp -s "$tmp/config/placeholder.conf" "$placeholder" || die 'Unexpected TLS placeholder content'
    grep -Fxq "# configuration file $placeholder:" "$tmp/nginx" || die 'TLS placeholder not active'
    conf=$placeholder
fi
awk -v host="$site" -v placeholder="$placeholder" -f ./check-nginx.awk "$tmp/config/nginx.conf" "$tmp/nginx"
for path in /etc/kerynex /opt/kerynex /etc/nginx/conf.d/kerynex.conf /etc/systemd/system/kerynex-*.service /var/lib/{kxpg,kxredis,kxnats}; do
    [[ ! -e $path && ! -L $path ]] || die "Refusing to overwrite $path"
done
for user in kxapp kxpg kxredis kxnats kxsite; do
    if getent passwd "$user" >/dev/null || getent group "$user" >/dev/null; then die "Existing account or group: $user"; fi
done
ss -H -lnt >"$tmp/ports"
for port in 3000 4222 5432 6379 8080 8081 8082 8444 9090; do
    if grep -Eq ":${port}[[:space:]]" "$tmp/ports"; then die "Busy port: $port"; fi
done
for app in server gateway worker sync admin; do
    test -x "bin/$app" || die "Missing executable: $app"
    "bin/$app" --help >/dev/null
done
test -s site/server.js && test -d site/.next/static || die 'Missing standalone website'
./runtime/nats-server -t -c "$tmp/config/nats.conf"
[[ $(awk '/MemAvailable:/{print int($2/1024)}' /proc/meminfo) -ge 1300 ]] || die 'Less than 1300 MiB available'
[[ $(df -Pm / | awk 'END{print $4}') -ge 20480 ]] || die 'Less than 20 GiB free'
cert=/etc/kerynex-tls/$site
[[ -r $cert/fullchain.pem && -r $cert/privkey.pem ]] || die "Missing TLS certificate for $site"
openssl x509 -in "$cert/fullchain.pem" -checkend 86400 -noout >/dev/null || die 'Certificate expiry too close'
openssl verify -purpose sslserver -verify_hostname "$site" -untrusted "$cert/fullchain.pem" "$cert/fullchain.pem" >/dev/null || die 'Invalid hostname, validity period or certificate chain'
openssl x509 -in "$cert/fullchain.pem" -pubkey -noout >"$tmp/public"
openssl pkey -passin pass: -in "$cert/privkey.pem" -pubout | cmp -s - "$tmp/public" || die 'TLS key mismatch'
echo 'Single-host preflight passed'
[[ $mode == --apply ]] || exit 0

# A valid certificate does not prove Nginx can still serve renewal challenges.
# Check the dedicated placeholder before installing accounts or writing data.
if [[ $conf == "$placeholder" ]]; then
    ./check-acme.sh "$site" || die 'TLS placeholder failed the local HTTP challenge check'
fi

for user in kxapp kxpg kxredis kxnats kxsite; do
    useradd -r -U -M -s /sbin/nologin "$user"
done
install -d -m 0755 /opt/kerynex /opt/kerynex/bin
./runtime.sh --install
export PATH="/opt/kerynex/runtime/pgsql/bin:$PATH"
install -d -m 0711 /etc/kerynex
install -m 0600 "$tmp/config/nginx.conf" /etc/kerynex/nginx.original
touch /etc/kerynex/single-host.install
install -m 0755 bin/* /opt/kerynex/bin/
cp -a site /opt/kerynex/
chown -hR root:root /opt/kerynex/site
chmod -R u=rwX,go=rX /opt/kerynex/site
install -d -m 0750 -o kxsite -g kxsite /opt/kerynex/site/.next/cache
install -m 0640 -g kxapp "$tmp/config/"{server,sync,worker,gateway}.yaml /etc/kerynex/
install -m 0640 -g kxnats "$tmp/config/nats.conf" /etc/kerynex/
install -m 0640 -g kxredis "$tmp/config/redis.conf" /etc/kerynex/
install -m 0644 "$tmp/units/"*.service /etc/systemd/system/
if [[ ${KERYNEX_RUSTFS:-0} == 1 ]]; then install_storage; fi
install -d -m 0700 -o kxpg -g kxpg /var/lib/kxpg
runuser -u kxpg -- "$(command -v initdb)" -D /var/lib/kxpg/data --encoding=UTF8 --locale=C --auth-local=peer --auth-host=reject
cat "$tmp/config/postgres.conf" >>/var/lib/kxpg/data/postgresql.conf
printf '%s\n' 'local all kxpg peer' 'host kerynex kerynex 127.0.0.1/32 scram-sha-256' >/var/lib/kxpg/data/pg_hba.conf
systemctl daemon-reload
systemctl start kerynex-{pg,nats,redis}.service
pg=(runuser -u kxpg --)
for _ in {1..30}; do
    "${pg[@]}" "$(command -v pg_isready)" -h /run/kxpg -d postgres -q && break
    sleep 1
done
"${pg[@]}" "$(command -v psql)" -X -h /run/kxpg -d postgres -v ON_ERROR_STOP=1 <"$tmp/config/bootstrap.sql"
(cd / && runuser -u kxapp -- /opt/kerynex/bin/server --config /etc/kerynex/server.yaml --migrate-postgres)
for spec in sync:8081 worker:8082 gateway:8444 server:8080 site:3000; do
    systemctl start "kerynex-${spec%:*}.service"
    url="http://127.0.0.1:${spec#*:}/healthz"
    [[ $spec != site:* ]] || url=http://127.0.0.1:3000/
    curl --noproxy '*' --retry 12 --retry-connrefused --retry-delay 2 --max-time 10 -fsS "$url" >/dev/null
done
# Publish only after the private endpoints have passed their readiness checks.
if [[ $conf == "$placeholder" ]]; then
    cmp -s "$tmp/config/placeholder.conf" "$conf" || die 'TLS placeholder changed'
    install -m 0600 "$conf" /etc/kerynex/nginx.placeholder
else
    [[ ! -e $conf && ! -L $conf ]] || die 'Nginx configuration appeared during installation'
fi
next=$(mktemp /etc/nginx/conf.d/.kerynex-XXXXXXXX)
install -m 0644 "$tmp/config/nginx.conf" "$next"
mv -T "$next" "$conf"
if ! nginx -t || ! systemctl reload nginx || ! sleep 1 || ! ./smoke.sh "$site"; then
    if [[ $conf == "$placeholder" ]]; then
        install -m 0644 /etc/kerynex/nginx.placeholder "$next"
        mv -T "$next" "$conf"
    else
        mv "$conf" /etc/kerynex/nginx.failed
    fi
    nginx -t && systemctl reload nginx
    die 'Public route withdrawn. Inspect private services and logs.'
fi
systemctl enable kerynex-{pg,nats,redis,sync,worker,gateway,server,site}.service
if [[ ${KERYNEX_RUSTFS:-0} == 1 ]]; then enable_storage; fi
echo 'Single-host installation complete'
