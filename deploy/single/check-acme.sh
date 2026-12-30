#!/usr/bin/env bash
# Only probe the local webroot. Never submit an ACME order or touch a certificate.
set -euo pipefail
umask 077
[[ $EUID == 0 && $# == 1 && $1 =~ ^[a-z0-9][a-z0-9.-]*[a-z0-9]$ ]] || exit 2
site=$1
root=/var/lib/kerynex-acme
created=()
probe=
cleanup() {
    if [[ -n $probe ]]; then rm -f -- "$probe"; fi
    for path in "${created[@]}"; do rmdir -- "$path" 2>/dev/null || true; done
}
trap cleanup EXIT
for path in "$root" "$root/.well-known" "$root/.well-known/acme-challenge"; do
    if [[ ! -e $path && $path != "$root" ]]; then
        mkdir -m 0755 -- "$path"
        created=("$path" "${created[@]}")
    fi
    [[ -d $path && ! -L $path && $(stat -c %u "$path") == 0 ]]
    [[ -z $(find "$path" -maxdepth 0 -perm /022 -print) ]]
done
probe=$(mktemp "$path/kerynex-XXXXXXXXXXXXXXXX")
openssl rand -hex 16 >"$probe"
chmod 0644 "$probe"
curl --noproxy '*' --resolve "$site:80:127.0.0.1" --max-time 10 -fsS \
    "http://$site/.well-known/acme-challenge/${probe##*/}" | cmp -s - "$probe"
echo 'Local HTTP challenge path verified'
