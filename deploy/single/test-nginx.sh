#!/usr/bin/env bash
# Test conflicts without reading or modifying the machine's Nginx installation.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
unset KERYNEX_SMTP_YAML KERYNEX_S3_YAML KERYNEX_S3_ENDPOINT KERYNEX_MEDIA_BASE_URL KERYNEX_OSS_YAML
site=im.example.org
placeholder=/etc/nginx/conf.d/zz-kerynex-tls.conf
KERYNEX_RUSTFS=1 ./render.sh "$tmp/conf" "$site"
grep -Fq "GetThreadHistory" "$tmp/conf/nginx.conf"
for method in PublishFollowUp ChangeFollowUp ListFollowUps FindSources ListRevisions ListMemories SetMemory ReadTaskMemory; do
    grep -F 'WorkspaceService' "$tmp/conf/nginx.conf" | grep -Fq "$method"
done
for method in SetTyping ConfirmActivity GetReceipts ActivitySettings; do
    grep -F 'ActivityService/' "$tmp/conf/nginx.conf" | grep -Fq "$method"
done
grep -F -A1 'ActivityService/' "$tmp/conf/nginx.conf" | grep -Fq 'limit_req zone=kerynex_activity '
# Browsing the workspace must never exhaust the shared message send budget.
grep -F -A1 'WorkspaceService/' "$tmp/conf/nginx.conf" | grep -Fq 'limit_req zone=kerynex_workspace '
grep -F -A1 'MessageService/SendMessage ' "$tmp/conf/nginx.conf" | grep -Fq 'limit_req zone=kerynex_send '
# Do not let a cold page load consume the page budget or classify other
# endpoints as static files based only on their suffix.
python3 - "$tmp/conf/nginx.conf" <<'PYTHON'
from pathlib import Path
import re
import sys

conf = Path(sys.argv[1]).read_text()
locations = re.findall(r"^    location ~ (\S+) \{\n(.*?)^    \}", conf, re.M | re.S)
static = [pattern for pattern, body in locations if "limit_req zone=kerynex_static " in body]
assert len(static) == 1, "expected a single static route"
route = re.compile(static[0])
for path in ("/_next/static/chunks/app/[locale]/page.js", "/_next/static/css/site.css",
             "/_next/static/media/font.woff2", "/apple-touch-icon.png", "/kerynex.svg",
             "/favicon.ico", "/llms.txt", "/api-data/api.json", "/api-data/descriptor.json",
             "/kerynex-context.json"):
    assert route.match(path), path
for path in ("/", "/download", "/_next/image", "/_next/static-other/a.js", "/fake.js",
             "/api-data/private.json", "/releases/android.json", "/api.v1.Test/file.js",
             "/kerynex-media/photo.png", "/kerynex.svg/extra"):
    assert not route.match(path), path
assert "location / {\n        limit_req zone=kerynex_pages burst=40 nodelay;" in conf
PYTHON
for method in CreateTask GetTask ListTasks UpdateTask; do
    grep -F 'TaskService' "$tmp/conf/nginx.conf" | grep -Fq "$method"
done
for method in RequestAccountDeletion DeleteAccount ReportMessage ContactSupport ListCases GrantAgentAccess RevokeAgentAccess ListAgentGrants; do
    grep -F 'SafetyService' "$tmp/conf/nginx.conf" | grep -Fq "$method"
done
for method in RequestHelpCode SubmitHelp ReadHelp DeleteByEmail; do
    grep -F 'HelpService' "$tmp/conf/nginx.conf" | grep -Fq "$method"
done
check() {
    awk -v host="$site" -v placeholder="$placeholder" -f ./check-nginx.awk "$tmp/conf/nginx.conf" "$tmp/live"
}
reject() {
    printf '%s\n' "$1" >"$tmp/live"
    if check 2>"$tmp/reason"; then echo "Missed conflict: $1" >&2; exit 1; fi
    grep -Fq 'already in use:' "$tmp/reason"
}
cat >"$tmp/live" <<'NGINX'
# server_name im.example.org;
server { server_name another.example.org; return 200 "ok; server_name im.example.org; #"; }
server_name notim.example.org im.another.org foo.example.org;
# limit_req_zone $remote_addr zone=kerynex_verify:128k rate=1r/s;
limit_req_zone $remote_addr zone=kerynex_verify_replica:128k rate=1r/s;
NGINX
check
reject 'server { listen 443 ssl; server_name "IM.Example.org."; }'
reject $'server_name other.example.org # comment\n im.example.org;'
for name in im.example.org .im.example.org .example.org '*.example.org' 'im.example.*'; do
    reject "server_name '$name';"
done
printf '# configuration file %s:\nserver_name %s;\n' "$placeholder" "$site" >"$tmp/live"
check
reject "$(cat "$tmp/live")
# configuration file /etc/nginx/conf.d/another.conf:
server_name $site;"
zones=$(grep -Eo 'zone=kerynex_[a-z_]+:' "$tmp/conf/nginx.conf" | cut -d= -f2 | tr -d : | sort -u)
for required in kerynex_verify kerynex_confirm kerynex_large kerynex_workspace kerynex_activity kerynex_static kerynex_pages; do grep -Fxq "$required" <<<"$zones"; done
for zone in $zones; do
    reject "limit_req_zone \$remote_addr zone=$zone:128k rate=1r/s;"
done
reject 'proxy_cache_path /tmp/cache keys_zone=kerynex_send:32m;'
reject 'upstream another { zone kerynex_login 64k; }'
printf '%s\n' 'limit_conn_zone $host zone=kerynex_large:128k;' >"$tmp/live"
if awk -f ./check-nginx.awk ./rustfs.maps.in "$tmp/live" 2>"$tmp/reason"; then exit 1; fi
grep -Fq 'already in use: kerynex_large' "$tmp/reason"
echo "PASS Nginx server names, TLS placeholder, storage upgrade and $(wc -w <<<"$zones" | tr -d ' ') rendered zones"
