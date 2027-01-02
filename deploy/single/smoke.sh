#!/bin/sh
# Resolve the shared virtual host locally and verify its certificate.
set -eu
site=${1:?website hostname}
[ "$#" -eq 1 ] || exit 2
request() {
    host=$1 path=$2 expected=$3
    shift 3
    status=$(curl --noproxy '*' --max-time 15 --resolve "$host:443:127.0.0.1" \
        --silent --show-error --output /dev/null --write-out '%{http_code}' "$@" "https://$host$path")
    [ "$status" = "$expected" ] || { echo "Unexpected HTTP $status for $path" >&2; return 1; }
}
for path in / /en /docs /en/docs /api /en/api /download /en/download; do
    request "$site" "$path" 200
done
for port in 8080 8081 8082 8444; do
    curl --noproxy '*' -fsS --max-time 5 "http://127.0.0.1:$port/healthz" >/dev/null
done
set -- -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' -d '{}'
request "$site" /api.v1.AuthService/GetClientConfig 200 "$@"
disabled=""
if [ -n "${KERYNEX_SMTP_YAML:-}" ]; then
    # Invalid input checks routing without sending mail.
    request "$site" /api.v1.AuthService/RequestVerifyCode 400 "$@"
else
    disabled="verification, "
    for route in RequestVerifyCode VerifyCode ResetPasswordConfirm; do
        request "$site" "/api.v1.AuthService/$route" 404 "$@"
    done
fi
request "$site" /api.v1.MessageService/GetThreadHistory 401 \
    -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
    -d '{"conversationId":"1","threadRootId":"1"}'
request "$site" /api.v1.ActivityService/ActivitySettings 401 "$@"
request "$site" /api.v1.ActivityService/Unknown 404 "$@"
# Validation precedes authentication. An empty request would only test 400.
probe_media() {
    request "$site" /api.v1.MediaService/PrepareUpload 401 \
        -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
        -d '{"fileName":"probe.bin","contentType":"application/octet-stream","purpose":3,"size":"1"}'
}
if [ "${KERYNEX_RUSTFS:-0}" = 1 ]; then
    probe_media
    request "$site" /kerynex-media/ 404
    request "$site" /kerynex-media/staging/00000000-0000-0000-0000-000000000000 403
    request "$site" /kerynex-media/private/00000000-0000-0000-0000-000000000000 403
elif [ -n "${KERYNEX_OSS_YAML:-}${KERYNEX_S3_YAML:-}" ]; then
    probe_media
else
    disabled="${disabled}media, "
    request "$site" /api.v1.MediaService/PrepareUpload 404 "$@"
fi
request "$site" /api.v1.PushService/RegisterToken 404 "$@"
for route in AgentService/ListMyAgents GroupService/ListGroups UserService/ListDevices; do
    request "$site" "/api.v1.$route" 401 "$@"
done
curl --noproxy '*' --max-time 10 -fsS --resolve "$site:443:127.0.0.1" "$@" \
    -D - -o /dev/null "https://$site/api.v1.AuthService/GetClientConfig" | \
    grep -qi "^Kerynex-Disabled-Features: ${disabled}push"
echo 'Website, health checks and public RPC boundaries passed'
