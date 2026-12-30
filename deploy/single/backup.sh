#!/usr/bin/env bash
# Stop writers first. Restart only units which were active before the backup.
set -euo pipefail
umask 077
[[ $EUID == 0 && $# == 2 && $1 == --apply && -f /etc/kerynex/single-host.install ]] || exit 2
reserve=1073741824
case ${BACKUP_TARGET:-external} in
  external)
    mount=/mnt/kerynex-backup
    mountpoint -q "$mount" && [[ $(stat -c %d "$mount") != "$(stat -c %d /var/lib)" ]] || { echo 'Separate backup mount required' >&2; exit 1; }
    ;;
  local)
    mount=/var/backups/kerynex
    [[ ! -L $mount ]]
    install -d -m 0700 "$mount"
    reserve=13958643712
    ;;
  *) exit 2 ;;
esac
[[ $2 =~ ^age1[a-z0-9]+$ ]]
/opt/kerynex/runtime/age -r "$2" </dev/null >/dev/null
dir=$(cd "$(dirname "$0")" && pwd)
exec 9>/run/kerynex-snapshot.lock
flock -n 9
sources=(/etc/kerynex /var/lib/kxpg /var/lib/kxnats)
if [[ -f /etc/kerynex/rustfs.env ]]; then sources+=(/var/lib/kxstore); fi
need=$(du -scB1 --apparent-size "${sources[@]}" | awk 'END{print $1}')
free=$(df -B1 "$mount" | awk 'END{print $4}')
((free>need+need/20+reserve)) || { echo 'Insufficient backup space' >&2; exit 1; }
archive="$mount/kerynex-$(date -u +%Y%m%dT%H%M%SZ).tar.gz.age"
restart=()
resume() {
    local rc=$?
    trap - EXIT
    if (("${#restart[@]}")); then systemctl start "${restart[@]}" || rc=1; fi
    exit "$rc"
}
trap resume EXIT
for name in gateway worker sync server rustfs nats pg; do
    unit=kerynex-$name.service
    [[ -f /etc/systemd/system/$unit ]] || continue
    if systemctl is-active --quiet "$unit"; then restart=("$unit" "${restart[@]}"); fi
    systemctl stop "$unit"
    [[ $(systemctl show "$unit" -p ActiveState --value) == inactive ]]
done
"$dir/snapshot.sh" pack / "$archive" "$2"
date +%s >/var/lib/kerynex-backup.time
echo "Encrypted backup completed: $archive"
