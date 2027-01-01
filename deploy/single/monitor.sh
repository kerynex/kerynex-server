#!/usr/bin/env bash
# Private textfile metrics and a failing systemd unit for alerts.
set -euo pipefail
umask 077
out=/run/kerynex-storage.prom
tmp=$(mktemp "$out.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
bad=0
emit() { printf 'kerynex_%s %s\n' "$1" "$2" >>"$tmp"; }
warn() { echo "Storage alert: $1" >&2; bad=1; }
now=$(date +%s)
emit storage_check_seconds "$now"
for path in / /var/lib/kxstore; do
    free=$(df -B1 "$path" | awk 'END{print $4}')
    if [[ $path == / ]]; then emit root_free_bytes "$free"; else emit storage_free_bytes "$free"; fi
    ((free>=12884901888)) || warn "low space on $path"
done
avail=$(awk '/MemAvailable:/{print $2}' /proc/meminfo)
emit host_available_bytes "$((avail*1024))"
((avail>=409600)) || warn 'host memory below 400 MiB'
mem=$(systemctl show kerynex-rustfs.service -p MemoryCurrent --value)
if [[ $mem =~ ^[0-9]+$ && ${#mem} -lt 16 ]]; then
    emit rustfs_memory_bytes "$mem"
    cg=$(systemctl show kerynex-rustfs.service -p ControlGroup --value)
    if [[ -n $cg && -r /sys/fs/cgroup$cg/memory.stat ]]; then
        inactive=$(awk '/^inactive_file /{print $2}' "/sys/fs/cgroup$cg/memory.stat")
        mem=$((mem>inactive ? mem-inactive : 0))
        emit rustfs_working_set_bytes "$mem"
        if [[ -r /sys/fs/cgroup$cg/memory.events ]]; then
            kills=$(awk '/^oom_kill /{print $2}' "/sys/fs/cgroup$cg/memory.events")
            emit rustfs_oom_kills "$kills"
            ((kills==0)) || warn 'RustFS OOM kill recorded'
        fi
    fi
    ((mem<483183821)) || warn 'RustFS above 90% of memory cap'
else
    warn 'memory accounting unavailable'
fi
if curl --noproxy '*' --max-time 4 -fsS http://127.0.0.1:9000/health >/dev/null; then
    emit rustfs_up 1
else
    emit rustfs_up 0
    warn 'RustFS unavailable'
fi
sql="SELECT committed,reserved,(SELECT count(*) FROM media_cleanup WHERE due_at<=now()),
 (SELECT coalesce(max(extract(epoch FROM now()-due_at))::bigint,0) FROM media_cleanup WHERE due_at<=now()),
 (SELECT count(*) FROM media_cleanup WHERE attempts>0) FROM media_capacity WHERE singleton"
if data=$(timeout 8 runuser -u kxpg -- /opt/kerynex/runtime/pgsql/bin/psql -XAtq -h /run/kxpg -d kerynex -v ON_ERROR_STOP=1 -c "$sql") &&
    [[ $data =~ ^[0-9]+(\|[0-9]+){4}$ ]]; then
    IFS='|' read -r used reserved due age retries <<<"$data"
    emit media_committed_bytes "$used"
    emit media_reserved_bytes "$reserved"
    emit media_quota_bytes 8589934592
    emit cleanup_due "$due"
    emit cleanup_oldest_seconds "$age"
    emit cleanup_deferred "$retries"
    ((used+reserved<7730941133)) || warn 'quota above 90%'
    ((age<300 && due<500 && retries==0)) || warn 'cleanup delayed or retrying'
else
    warn 'capacity query failed'
fi
# Expose counts only. No email, case, account or receipt identifiers.
sql="SELECT count(*) FILTER (WHERE completed_at IS NULL),
 count(*) FILTER (WHERE completed_at IS NULL AND (attempts>0 OR requested_at<now()-interval '1 hour')),
 (SELECT count(*) FROM safety_review_queue),
 (SELECT count(*) FROM safety_review_queue WHERE review_by<=now()),
 (SELECT count(*) FROM safety_review_queue WHERE review_by>now() AND review_by<=now()+interval '1 hour'),
 (SELECT count(*) FROM safety_review_queue WHERE reason IN ('unsafe','abuse'))
 FROM account_erasure"
if data=$(timeout 8 runuser -u kxpg -- /opt/kerynex/runtime/pgsql/bin/psql -XAtq -h /run/kxpg -d kerynex -v ON_ERROR_STOP=1 -c "$sql") &&
    [[ $data =~ ^[0-9]+(\|[0-9]+){5}$ ]]; then
    IFS='|' read -r jobs delayed cases overdue soon urgent <<<"$data"
    emit erasure_pending "$jobs"
    emit erasure_delayed "$delayed"
    emit cases_open "$cases"
    emit cases_overdue "$overdue"
    emit cases_due_soon "$soon"
    emit cases_urgent "$urgent"
    ((delayed==0 && overdue==0)) || warn 'privacy cleanup or case review overdue'
else
    warn 'privacy metrics unavailable'
fi
# Emit aggregates only. Never export address, IP or reservation identifiers.
sql="SELECT coalesce(max(used) FILTER (WHERE scope='global' AND expires_at>now()),0),
 count(*) FILTER (WHERE scope='ip' AND used>=20 AND expires_at>now()),
 count(*) FILTER (WHERE expires_at<now()-interval '30 minutes'),
 pg_total_relation_size('verification_budgets') FROM verification_budgets"
if data=$(timeout 8 runuser -u kxpg -- /opt/kerynex/runtime/pgsql/bin/psql -XAtq -h /run/kxpg -d kerynex -v ON_ERROR_STOP=1 -c "$sql") &&
    [[ $data =~ ^[0-9]+(\|[0-9]+){3}$ ]]; then
    IFS='|' read -r attempts saturated stale bytes <<<"$data"
    emit verification_attempts_today "$attempts"
    emit verification_saturated_sources "$saturated"
    emit verification_expired_buckets "$stale"
    emit verification_budget_bytes "$bytes"
    ((attempts<900)) || warn 'verification attempts reached 90% of daily limit'
    ((stale==0)) || warn 'verification budget cleanup overdue'
else
    warn 'verification budget query failed'
fi
last=0
if [[ -s /var/lib/kerynex-backup.time ]]; then read -r last </var/lib/kerynex-backup.time; fi
emit last_backup_seconds "$last"
# An explicit opt-out applies only until backups are configured.
if [[ ${KERYNEX_BACKUP_REQUIRED:-1} == 0 && ! -e /etc/kerynex/backup.env && ! -L /etc/kerynex/backup.env && $last == 0 ]] &&
    ! systemctl is-enabled --quiet kerynex-backup.timer && ! systemctl is-active --quiet kerynex-backup.timer; then
    emit backup_required 0
else
    emit backup_required 1
    ((last>0 && now-last<129600)) || warn 'no successful backup within 36 hours'
fi
# A recent local snapshot must not mask a detached backup disk or a
# subsequent failed run. systemd reads backup.env without evaluating shell.
if [[ -f /etc/kerynex/backup.env ]]; then
    case ${BACKUP_TARGET:-external} in
        external)
            target=/mnt/kerynex-backup
            if mountpoint -q "$target" && [[ $(stat -c %d "$target") != "$(stat -c %d /var/lib)" ]]; then
                emit backup_mount_ready 1
            else
                emit backup_mount_ready 0
                warn 'separate backup mount unavailable'
            fi ;;
        local) ;;
        *) warn 'unknown backup target' ;;
    esac
    if systemctl is-failed --quiet kerynex-backup.service; then
        emit backup_failed 1
        warn 'last backup service failed'
    else
        emit backup_failed 0
    fi
fi
emit storage_alert "$bad"
mv -T "$tmp" "$out"
exit "$bad"
