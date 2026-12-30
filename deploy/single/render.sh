#!/usr/bin/env bash
# Create a new private directory. This script never contacts a host or restarts a service.
set -euo pipefail
umask 077
source_dir=$(cd "$(dirname "$0")" && pwd)
out=${1:?new private output directory}
site=${2:?website hostname}
[[ $# == 2 ]] || exit 2
[[ $site =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ && ${#site} -le 253 ]] || exit 2
mkdir -m 700 -- "$out"
cd "$out"
pg=$(openssl rand -hex 24)
redis=$(openssl rand -hex 24)
nats=$(openssl rand -hex 24)

for name in server sync gateway worker; do
    case $name in
        server) port=8080; pool=6; address=listen ;;
        gateway) port=8444; pool=3; address=listen ;;
        sync) port=8081; pool=4; address=health ;;
        worker) port=8082; pool=2; address=health ;;
    esac
    cat >"$name.yaml" <<YAML
$address: {host: "127.0.0.1", port: $port}
nats:
  url: "nats://demo:$nats@127.0.0.1:4222"
  deny_stream_recreate: true
log: {level: "info"}
YAML
    if [[ $name != worker ]]; then
        cat >>"$name.yaml" <<YAML
postgres:
  host: "127.0.0.1"
  port: 5432
  user: "kerynex"
  password: "$pg"
  dbname: "kerynex"
  sslmode: "disable"
  max_conns: $pool
redis:
  addrs: ["127.0.0.1:6379"]
  password: "$redis"
YAML
    fi
    if [[ $name == server || $name == sync ]]; then
        echo 'storage: {message: postgres, update: postgres}' >>"$name.yaml"
    fi
done
cat >>server.yaml <<YAML
grpc:
  listen: {host: "127.0.0.1", port: 9090}
auth:
  bcrypt_cost: 12
  access_token_ttl: "2h"
  refresh_token_ttl: "168h"
webhook: {skip_url_validation: false}
rate_limit: {disabled: false, max_requests: 200, window: "1m"}
client:
  gateway_ws_url: "wss://$site/ws"
  login: {email_enabled: true, phone_enabled: false}
YAML
echo 'fcm: {enabled: false}' >>worker.yaml
cat >redis.conf <<CONF
bind 127.0.0.1
port 6379
dir /var/lib/kxredis
requirepass $redis
maxmemory 48mb
maxmemory-policy noeviction
appendonly no
save ""
CONF
cat >nats.conf <<CONF
listen: "127.0.0.1:4222"
authorization { user: "demo", password: "$nats" }
jetstream {
    store_dir: "/var/lib/kxnats"
    max_memory_store: 160MB
    max_file_store: 2GB
}
CONF
cat >postgres.conf <<'CONF'
listen_addresses = '127.0.0.1'
port = 5432
unix_socket_directories = '/run/kxpg'
shared_buffers = 64MB
work_mem = 1MB
maintenance_work_mem = 16MB
max_connections = 24
max_wal_size = 512MB
password_encryption = 'scram-sha-256'
CONF
cat >bootstrap.sql <<SQL
CREATE ROLE kerynex LOGIN PASSWORD '$pg';
CREATE DATABASE kerynex OWNER kerynex;
SQL
# Only expose routes when a private provider fragment was supplied.
printf 'verify:\n  sms: {provider: "log"}\n' >>server.yaml
disabled=""
filters=(-e "")
if [[ -n ${KERYNEX_SMTP_YAML:-} ]]; then
    [[ $KERYNEX_SMTP_YAML = /* && -s $KERYNEX_SMTP_YAML ]] || exit 2
    printf '  email:\n    provider: smtp\n    smtp:\n' >>server.yaml
    sed 's/^/      /' "$KERYNEX_SMTP_YAML" >>server.yaml
    printf '\n' >>server.yaml
else
    echo '  email: {provider: "log"}' >>server.yaml
    disabled="verification, "
    filters+=(-e '/# BEGIN SMTP/,/# END SMTP/d')
fi
case ${KERYNEX_RUSTFS:-0} in
  0) ;;
  1)
    [[ -z ${KERYNEX_S3_YAML:-}${KERYNEX_OSS_YAML:-}${KERYNEX_S3_ENDPOINT:-}${KERYNEX_MEDIA_BASE_URL:-} ]] || exit 2
    access=$(openssl rand -hex 10)
    secret=$(openssl rand -hex 24)
    cat >rustfs.env <<ENV
RUSTFS_ACCESS_KEY=$access
RUSTFS_SECRET_KEY=$secret
RUSTFS_CONSOLE_ENABLE=false
RUSTFS_REGION=us-east-1
ENV
    cat >rustfs.yaml <<YAML
minio:
  endpoint: "127.0.0.1:9000"
  bucket: kerynex-media
  access_key: "$access"
  secret_key: "$secret"
  region: us-east-1
  use_ssl: false
  ensure_bucket: true
  managed_avatars: true
media:
  enabled: true
  provider: s3
  public_base_url: "https://$site/kerynex-media"
  limits:
    quota_bytes: 8589934592
    min_free_bytes: 12884901888
    disk_path: /var/lib
    large_transfers: 2
  s3:
    presign_endpoint: "$site"
    presign_use_ssl: true
    force_path_style: true
YAML
    filters+=(-e "/# STORAGE MAPS/r $source_dir/rustfs.maps.in" -e "/# STORAGE LOCATIONS/r $source_dir/rustfs.conf.in")
    ;;
  *) exit 2 ;;
esac
if [[ -f rustfs.yaml ]]; then
    cat rustfs.yaml >>server.yaml
elif [[ -n ${KERYNEX_S3_YAML:-} ]]; then
    [[ -z ${KERYNEX_OSS_YAML:-} && $KERYNEX_S3_YAML = /* && -s $KERYNEX_S3_YAML ]] || exit 2
    [[ ${KERYNEX_MEDIA_BASE_URL:-} =~ ^https://[a-zA-Z0-9./_-]+$ ]] || exit 2
    [[ ${KERYNEX_S3_ENDPOINT:-} =~ ^[a-zA-Z0-9.-]+(:[0-9]+)?$ ]] || exit 2
    style=${KERYNEX_S3_PATH_STYLE:-true}
    [[ $style = true || $style = false ]] || exit 2
    printf 'minio:\n' >>server.yaml
    sed 's/^/  /' "$KERYNEX_S3_YAML" >>server.yaml
    cat >>server.yaml <<YAML

media:
  enabled: true
  provider: s3
  public_base_url: "$KERYNEX_MEDIA_BASE_URL"
  s3:
    presign_endpoint: "$KERYNEX_S3_ENDPOINT"
    presign_use_ssl: true
    force_path_style: $style
YAML
elif [[ -n ${KERYNEX_OSS_YAML:-} ]]; then
    [[ $KERYNEX_OSS_YAML = /* && -s $KERYNEX_OSS_YAML ]] || exit 2
    [[ ${KERYNEX_MEDIA_BASE_URL:-} =~ ^https://[a-zA-Z0-9./_-]+$ ]] || exit 2
    printf 'media:\n  enabled: true\n  provider: oss\n  public_base_url: "%s"\n  oss:\n' "$KERYNEX_MEDIA_BASE_URL" >>server.yaml
    sed 's/^/    /' "$KERYNEX_OSS_YAML" >>server.yaml
    printf '\n' >>server.yaml
else
    echo 'media: {enabled: false}' >>server.yaml
    disabled+="media, "
    filters+=(-e '/# BEGIN MEDIA/,/# END MEDIA/d')
fi
sed -e "s/@SITE@/$site/g" -e "s/@DISABLED@/${disabled}push/" "${filters[@]}" "$source_dir/nginx.conf.in" >nginx.conf
# Match only a dedicated, known TLS placeholder before replacing it.
cat >placeholder.conf <<'CONF'
server {
    listen 80;
    server_name @SITE@;
    location ^~ /.well-known/acme-challenge/ {
        root /var/lib/kerynex-acme;
        default_type text/plain;
        try_files $uri =404;
    }
    location / { return 308 https://@SITE@$request_uri; }
}
server {
    listen 443 ssl;
    server_name @SITE@;
    ssl_certificate /etc/kerynex-tls/@SITE@/fullchain.pem;
    ssl_certificate_key /etc/kerynex-tls/@SITE@/privkey.pem;
    return 404;
}
CONF
sed -i.bak "s/@SITE@/$site/g" placeholder.conf
rm placeholder.conf.bak
