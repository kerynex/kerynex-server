#!/usr/bin/env bash
# Render native units into a staging directory.
set -euo pipefail
out=${1:?unit output directory}
mkdir -p "$out"
for name in pg redis nats server gateway sync worker site; do
    user=kxapp
    after=network.target
    extra=""
    case $name in
        pg) user=kxpg
            command="/opt/kerynex/runtime/pgsql/bin/postgres -D /var/lib/kxpg/data"
            extra="RuntimeDirectory=kxpg
RuntimeDirectoryMode=0700
StateDirectory=kxpg
KillSignal=SIGINT
TimeoutStartSec=150
ExecStartPost=/bin/bash -c 'for i in {1..60}; do /opt/kerynex/runtime/pgsql/bin/pg_isready -q -t 1 -h /run/kxpg -d postgres && exit 0; sleep 1; done; exit 1'" ;;
        redis) user=kxredis
            command="/opt/kerynex/runtime/redis-server /etc/kerynex/redis.conf"
            extra="StateDirectory=kxredis" ;;
        nats) user=kxnats
            command="/opt/kerynex/runtime/nats-server -c /etc/kerynex/nats.conf"
            extra="StateDirectory=kxnats" ;;
        site) user=kxsite
            command="/opt/kerynex/runtime/node --max-old-space-size=160 /opt/kerynex/site/server.js"
            extra="WorkingDirectory=/opt/kerynex/site
Environment=HOSTNAME=localhost NODE_OPTIONS=--dns-result-order=ipv4first PORT=3000 NODE_ENV=production NEXT_TELEMETRY_DISABLED=1
ReadWritePaths=/opt/kerynex/site/.next/cache" ;;
        *) after="kerynex-pg.service kerynex-redis.service kerynex-nats.service"
           command="/opt/kerynex/bin/$name --config /etc/kerynex/$name.yaml" ;;
    esac
    if [[ $name == server && ${KERYNEX_RUSTFS:-0} == 1 ]]; then after+=" kerynex-rustfs.service"; fi
    # When starting together, let sync create JetStream streams and attach
    # its consumers first. Ordering alone must not start an inactive unit.
    wants=$after
    case $name in
        sync) health_port=8081 ;;
        worker|server|gateway)
            after+=" kerynex-sync.service"
            case $name in
                worker) health_port=8082 ;;
                server) health_port=8080 ;;
                gateway) health_port=8444 ;;
            esac ;;
        *) health_port= ;;
    esac
    if [[ -n $health_port ]]; then
        extra="ExecStartPost=/usr/bin/env curl --noproxy '*' -fsS --retry 25 --retry-delay 1 --retry-connrefused --max-time 2 --retry-max-time 60 --output /dev/null http://127.0.0.1:$health_port/healthz"
    fi
    cat >"$out/kerynex-$name.service" <<UNIT
[Unit]
Description=Kerynex $name
After=$after
Wants=$wants
StartLimitIntervalSec=120
StartLimitBurst=10

[Service]
Type=simple
User=$user
Group=$user
Environment=GOMAXPROCS=2
$extra
ExecStart=$command
UMask=0077
Restart=on-failure
RestartSec=5
TimeoutStopSec=60
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
LimitNOFILE=8192

[Install]
WantedBy=multi-user.target
UNIT
done

[[ ${KERYNEX_RUSTFS:-0} == 1 ]] || exit 0
cat >"$out/kerynex-rustfs.service" <<'UNIT'
[Unit]
Description=Kerynex RustFS
After=network.target
Before=kerynex-server.service

[Service]
User=kxstore
Group=kxstore
EnvironmentFile=/etc/kerynex/rustfs.env
WorkingDirectory=/var/lib/kxstore
ExecStart=/opt/kerynex/runtime/rustfs server --address 127.0.0.1:9000 /var/lib/kxstore
ExecStartPost=/bin/bash -c 'for i in {1..30}; do curl --noproxy 127.0.0.1 --max-time 2 -fs http://127.0.0.1:9000/health >/dev/null && exit 0; sleep 1; done; exit 1'
TimeoutStartSec=120
StateDirectory=kxstore
StateDirectoryMode=0700
ProtectSystem=strict
ReadWritePaths=/var/lib/kxstore
PrivateTmp=true
ProtectHome=true
NoNewPrivileges=true
UMask=0077
CPUQuota=100%
MemoryAccounting=true
MemoryMax=512M
LimitNOFILE=8192
Restart=on-failure
RestartSec=5
TimeoutStopSec=90

[Install]
WantedBy=multi-user.target
UNIT
case ${KERYNEX_BACKUP_REQUIRED:-1} in
    0|1) ;;
    *) echo 'Expected KERYNEX_BACKUP_REQUIRED=0 or 1' >&2; exit 2 ;;
esac
cat >"$out/kerynex-monitor.service" <<UNIT
[Unit]
Description=Kerynex storage and backup health check
After=kerynex-server.service

[Service]
Type=oneshot
EnvironmentFile=-/etc/kerynex/backup.env
Environment=KERYNEX_BACKUP_REQUIRED=${KERYNEX_BACKUP_REQUIRED:-1}
ExecStart=/opt/kerynex/ops/storage/monitor.sh
TimeoutStartSec=30
UNIT
cat >"$out/kerynex-monitor.timer" <<'UNIT'
[Unit]
Description=Check Kerynex storage every minute
[Timer]
OnBootSec=2min
OnUnitActiveSec=1min
AccuracySec=5s
[Install]
WantedBy=timers.target
UNIT
cat >"$out/kerynex-backup.service" <<'UNIT'
[Unit]
Description=Encrypted Kerynex cold backup
[Service]
Type=oneshot
EnvironmentFile=/etc/kerynex/backup.env
ExecStart=/opt/kerynex/ops/storage/backup.sh --apply ${AGE_RECIPIENT}
TimeoutStartSec=infinity
UNIT
cat >"$out/kerynex-backup.timer" <<'UNIT'
[Unit]
Description=Daily encrypted Kerynex cold backup
[Timer]
OnCalendar=*-*-* 03:30:00
[Install]
WantedBy=timers.target
UNIT
