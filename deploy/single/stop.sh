#!/usr/bin/env bash
# Withdraw only the virtual host owned by this package. Keep the data.
set -euo pipefail
[[ ${1:-} == --apply && $EUID == 0 ]] || { echo 'Usage: stop.sh --apply (as root)' >&2; exit 1; }
test -f /etc/kerynex/single-host.install
conf=/etc/nginx/conf.d/kerynex.conf
if [[ -f /etc/kerynex/nginx.placeholder ]]; then
    conf=/etc/nginx/conf.d/zz-kerynex-tls.conf
    if ! cmp -s "$conf" /etc/kerynex/nginx.placeholder; then
        cmp -s "$conf" /etc/kerynex/nginx.original || { echo 'Nginx configuration changed. Review manually.' >&2; exit 1; }
        next=$(mktemp /etc/nginx/conf.d/.kerynex-XXXXXXXX)
        install -m 0644 /etc/kerynex/nginx.placeholder "$next"
        mv -T "$next" "$conf"
        if ! nginx -t || ! systemctl reload nginx; then
            install -m 0644 /etc/kerynex/nginx.original "$next"
            mv -T "$next" "$conf"
            exit 1
        fi
    fi
elif [[ -e $conf ]]; then
    cmp -s "$conf" /etc/kerynex/nginx.original || { echo 'Nginx configuration changed. Review manually.' >&2; exit 1; }
    mv "$conf" /etc/kerynex/nginx.disabled
    if ! nginx -t || ! systemctl reload nginx; then
        mv /etc/kerynex/nginx.disabled "$conf"
        exit 1
    fi
fi
for name in monitor backup; do
    if [[ -f /etc/systemd/system/kerynex-$name.timer ]]; then
        systemctl disable --now "kerynex-$name.timer"
    fi
done
for name in site gateway server worker sync rustfs nats redis pg; do
    if [[ -f /etc/systemd/system/kerynex-$name.service ]]; then
        systemctl disable --now "kerynex-$name.service"
    fi
done
