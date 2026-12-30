#!/usr/bin/env bash
# Sourced by upgrade-storage.sh. Only the active root-owned receipt is eligible.
# Keep the PostgreSQL dump and object store for a separate recovery drill.

replace_file() {
    local staged
    staged=$(mktemp "$(dirname "$2")/.kerynex.XXXXXXXX")
    cp -p -- "$1" "$staged"
    mv -T -- "$staged" "$2"
}

check_receipt() {
    : "${old:?}" "${vhost:?}" "${site:?}" "${ops:?}" "${storage_ops:?}"
    [[ -d $old && ! -L $old && $(stat -c '%u:%a' "$old") == 0:700 ]]
    [[ $(cat "$old/site") == "$site" && $(cat "$old/vhost") == "$vhost" ]]
    (cd "$old" && sha256sum --quiet -c originals.sha256)
}

wait_api() {
    curl --noproxy '*' --retry 12 --retry-connrefused --retry-delay 2 -fsS --max-time 5 http://127.0.0.1:8080/healthz >/dev/null
}

rollback_storage() {
    local archive file unit
    check_receipt
    if [[ -f $old/published ]]; then
        if ! cmp -s "$old/nginx.conf" "$vhost"; then
            cmp -s "$old/new.conf" "$vhost" || die 'Virtual host changed after publication. Review manually.'
            replace_file "$old/nginx.conf" "$vhost"
        fi
        nginx -t
        systemctl reload nginx
        replace_file "$old/nginx.original" /etc/kerynex/nginx.original
    fi
    if [[ -f $old/switching ]]; then
        systemctl stop kerynex-server
        replace_file "$old/server" /opt/kerynex/bin/server
        replace_file "$old/server.yaml" /etc/kerynex/server.yaml
        systemctl start kerynex-server
        wait_api
    fi
    if [[ -f $old/uid ]]; then
        [[ $(id -u kxstore) == "$(cat "$old/uid")" ]]
        for unit in kerynex-{backup.timer,backup.service,monitor.timer,monitor.service,rustfs.service}; do
            file=/etc/systemd/system/$unit
            if [[ -f $file && ! -L $file ]]; then
                if [[ $unit == *.timer || $unit == kerynex-rustfs.service ]]; then
                    systemctl disable --now "$unit"
                else
                    systemctl stop "$unit"
                fi
                mv -T "$file" "$old/$unit"
            fi
        done
        systemctl daemon-reload
        if [[ -d /var/lib/kxstore ]]; then
            archive=$(mktemp -d /var/lib/kerynex-retired.XXXXXXXX)
            printf '%s\n' "$archive" >"$old/retired-path"
            mv -T /var/lib/kxstore "$archive/kxstore"
        fi
        if [[ -f /etc/kerynex/rustfs.env ]]; then
            mv /etc/kerynex/rustfs.env "$old/"
        fi
        if [[ -d $storage_ops ]]; then mv -T "$storage_ops" "$old/storage"; fi
        if [[ -f $old/created-ops && -d $ops ]]; then rmdir --ignore-fail-on-non-empty "$ops"; fi
        userdel kxstore
    fi
    for file in /opt/kerynex/runtime/{rustfs,age,RUSTFS-LICENSE,AGE-LICENSE}; do
        if [[ -f $file ]]; then mv "$file" "$old/"; fi
    done
    archive=$(mktemp -d /opt/kerynex/rolled-back.XXXXXXXX)
    mv -T "$old" "$archive/receipt"
    echo "Application rollback complete. Retained additive migrations and private recovery files in $archive"
}
