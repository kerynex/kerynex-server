#!/usr/bin/env bash
# Shared by first installation and the explicit migration path.
ops=/opt/kerynex/ops
storage_ops=$ops/storage

# An existing operations directory belongs to the previous installation.
# Never widen its permissions or replace any of its files.
check_ops() {
    if [[ -e $ops || -L $ops ]]; then
        [[ -d $ops && ! -L $ops && $(stat -c %u "$ops") == 0 ]] || return 1
        [[ -z $(find "$ops" -maxdepth 0 -perm /022 -print) ]] || return 1
    fi
    [[ ! -e $storage_ops && ! -L $storage_ops ]]
}

check_storage() {
    local tool
    : "${tmp:?private staging directory}"
    for tool in sha256sum find mountpoint flock timeout gzip tar stat sync; do
        command -v "$tool" >/dev/null || return 1
    done
    [[ $(runtime/rustfs --version) == "rustfs 1.1.0"* && -x runtime/age ]]
    check_ops || { echo 'Unsafe or occupied storage operations path' >&2; return 1; }
    for tool in /var/lib/kxstore /etc/kerynex/rustfs.env /etc/systemd/system/kerynex-{rustfs.service,monitor.timer,monitor.service,backup.timer,backup.service}; do
        [[ ! -e $tool && ! -L $tool ]] || { echo "Storage path already exists: $tool" >&2; return 1; }
    done
    if getent passwd kxstore >/dev/null || getent group kxstore >/dev/null; then return 1; fi
    ss -H -lnt >"$tmp/storage-ports"
    if grep -Eq ':9000[[:space:]]' "$tmp/storage-ports"; then return 1; fi
    [[ $(df -Pm /var/lib | awk 'END{print $4}') -ge 20480 ]]
}
install_ops() {
    check_ops
    if [[ ! -d $ops ]]; then mkdir -m 0700 "$ops"; fi
    mkdir -m 0700 "$storage_ops"
    install -m 0700 monitor.sh backup.sh snapshot.sh "$storage_ops/"
}
install_storage() {
    useradd -r -U -M -s /sbin/nologin kxstore
    if [[ -n ${1:-} ]]; then id -u kxstore >"$1/uid"; fi
    install -d -m 0700 -o kxstore -g kxstore /var/lib/kxstore
    install -m 0600 "$tmp/config/rustfs.env" /etc/kerynex/
    install_ops
    install -m 0644 "$tmp/units"/kerynex-{backup,monitor}.{timer,service} "$tmp/units/kerynex-rustfs.service" /etc/systemd/system/
    systemctl daemon-reload
    systemctl start kerynex-rustfs.service
    curl --noproxy '*' --retry 15 --retry-connrefused --retry-delay 2 -fsS --max-time 5 http://127.0.0.1:9000/health >/dev/null
    [[ $(systemctl show -p MemoryMax --value kerynex-rustfs.service) == 536870912 ]]
}
enable_storage() {
    systemctl enable kerynex-rustfs.service
    systemctl enable --now kerynex-monitor.timer
}
