# 单机文件存储与恢复

只在专用 Linux x86-64 主机启用。RustFS 1.1.0 由独立账号运行，使用单个数据目录，不提供磁盘冗余。Nginx 只在本项目域名下转发指定对象路径，沿用现有 TLS 证书和续期路径。关闭管理控制台，9000 只监听回环。避免公开该端口或在代理、CDN 和客户端日志中记录签名查询串。

## 构建和预检

在本地执行构建。需要 unzip。构建机下载校验过的 RustFS musl 压缩包，通过 Go 模块校验构建 age 1.4.0。发布包包含许可证，目标机无需 Docker。使用相同版本的软件做恢复演练，升级前保存原发布包。

```sh
KERYNEX_RUSTFS=1 ./deploy/single/build.sh /tmp/kerynex-linux-amd64.tar.gz
```

以下命令仅供日后维护窗口使用。在目标机核对归档摘要后解包并进入发布目录，以 root 执行。按主机状态选择一种模式。

| 场景 | 只检查 | 执行变更 |
| --- | --- | --- |
| 首次安装 | `KERYNEX_RUSTFS=1 ./install.sh --check kerynex.example.org` | `KERYNEX_RUSTFS=1 ./install.sh --apply kerynex.example.org` |
| 已有单机版，媒体关闭 | `./upgrade-storage.sh --check kerynex.example.org` | `./upgrade-storage.sh --apply kerynex.example.org` |

升级入口适用于脚本管理、无存量文件、全 PostgreSQL、验证码投递仍关闭的实例。预检要求 900 MiB 可用内存、根盘与数据盘各有 20 GiB 空间，检查版本、端口和专属站点。若配置已手动修改，先审阅差异。脚本保留现有账号和数据库凭据，不更改邮件设置、证书、其他站点或 DNS。首次安装支持同时传入私有 SMTP 片段。内置存储与外部存储片段互斥。

### 已有实例的兼容检查

- /opt/kerynex/ops 可已存在，须为 root 持有的真实目录，组和其他账号不能写入。安装程序保持旧文件和权限，使用独立的 storage 子目录。已有同名子目录、链接或单元会阻止安装。
- 虚拟主机须与 nginx.original 逐字节一致，或与当前发行版使用同一域名生成的关闭媒体、关闭验证码模板一致。第二种检查仅忽略整行注释、空行及行首行尾空白。指令、参数和顺序必须一致。若预检拒绝，先人工审核，勿直接替换基线文件。
- 预检包含依赖、运行用户、资源、端口、域名和迁移状态检查。升级前检查备份、更新窗口和 TLS。使用 `./test-upgrade.sh` 运行本地夹具测试，Linux root 环境会额外覆盖目录权限和链接检查。
- 离线预演可设置 KERYNEX_EXISTING_DIR 和 KERYNEX_PREVIEW_DIR 后执行 `./upgrade-storage.sh --preview kerynex.example.org`。输入目录包括 server.yaml、nginx.conf 和可选的 nginx.original。未提供基线时仅允许匹配当前关闭媒体的模板。目标必须为新的绝对路径。使用模拟凭据，勿提交或分享预演产物。

### 切换和回滚

升级会短暂停止 API。开始前请单独备份旧实例，避免在维护窗口内写入。升级和冷备份共用互斥锁。脚本使用仅 root 可访问的 /opt/kerynex/storage-upgrade 保存旧程序、服务配置、原始基线、切换前的实际站点、升级配置和校验清单。迁移前另存 PostgreSQL 逻辑备份并检查可读性。切换前再次核对文件。接口测试用合法的匿名请求确认鉴权。通过后才启用开机启动与监控，定时备份另行启用。

若升级途中失败，脚本会尝试恢复旧应用和虚拟主机，停用本轮的存储相关单元并归档新增文件。若进程被强制终止或回滚失败，先检查日志、升级目录、系统单元和数据，勿反复执行安装。升级已成功且需要回退时，在同一已校验发行包目录执行以下命令。域名须与升级时一致，安装文件和回滚副本须通过校验。

```sh
./upgrade-storage.sh --rollback kerynex.example.org
```

回滚会关闭附件服务。升级后的 PostgreSQL 表和数据保留，避免丢失升级以来的消息。回退后请确认原服务可以正常访问数据库。归档保存在 /opt/kerynex/rolled-back.*/receipt，retired-path 指向原对象存储数据所在的私有目录。原始上传内容和存储凭据均应按敏感数据保管。回滚完成后核对原服务健康、登录、旁站和续期路径。若数据库已有文件，禁止自动初始化空桶，必须成套恢复存储、配置及对应数据库。若需恢复到备份时的数据库状态，在独立环境用 pg_restore 将 database.dump 还原到新建空库并核对数据。不要直接覆盖当前数据库。

## 默认保护

- systemd 限制 RustFS 使用 1 核、512 MiB 内存。此限制针对低流量环境，需观察工作集、主机余量和 OOM 事件。主机需支持 systemd 内存与 CPU 控制。
- 直传仍经 Nginx，占本机带宽。按签名约束的 Content-Length 区分大文件，达到 10,000,000 字节时最多同时传两份，另限制两路大文件桶内复制。每个 IP 每秒 20 次对象请求，允许短时排队，站点对象连接上限 12。超过入口上限返回 429。在有效期内退避重试，过期重新申请。
- 媒体接口维持单文件 100 MiB、头像 5 MiB 以及账号日限额。使用专用桶 kerynex-media。开启 managed_avatars 时，服务端管理该本机桶的读取策略，仅 public/ 下已校验的头像允许匿名读取。不要与其他应用共用此桶。私有附件由 RPC 鉴权签发临时链接。
- PostgreSQL 迁移 4 用事务管理全库 8 GiB 媒体配额。每份至少计 16 KiB，签发前为两份副本预留，确认后将其中一份转为正式用量。过期未上传、失败和暂存副本由后台成功清理后释放。查询磁盘失败、超额或预计写完后不足 12 GiB 时拒绝新申请，既有文件仍可下载。保留空间检查使用 /var/lib，要求与数据目录位于同一文件系统。
- 这是应用配额，不能约束绕过应用写桶、文件系统元数据、日志和其他服务。不要手工写桶或截断 files 和 media_cleanup。配额与告警阈值如有修改应同步更新监控脚本。详细保留周期见[清理规则](../../docs/MAIL_MEDIA.md)。

## 本地监控

配置备份后，监控同时检查最近一次任务是否失败。使用外部目标时，还会核对挂载点和数据盘是否独立。即使近期已有备份，目标盘掉线或任务失败仍会告警。修复后先手工执行备份并核对摘要，再检查告警是否解除。

每分钟执行一次，生成仅 root 可读的 /run/kerynex-storage.prom，不新增公网接口。查看 journal 和指标，或接入已有采集及告警系统。默认无邮件推送。默认要求 36 小时内有成功备份。允许数据丢失的环境可在安装或升级时显式设置 `KERYNEX_BACKUP_REQUIRED=0`，此时监控输出 `kerynex_backup_required 0`，其余告警照常运行。存在 backup.env、备份成功记录、已开启或运行中的备份定时器时会自动恢复备份时效检查。该设置不会启用或禁用备份任务。

```sh
systemctl status kerynex-monitor.timer
journalctl -u kerynex-monitor.service --since today
cat /run/kerynex-storage.prom
```

告警覆盖可用内存低于 400 MiB、存储内存接近上限、cgroup v2 OOM 记录、根盘或数据盘低于 12 GiB、配额使用达 90%、到期任务至少 500 条或等待 5 分钟、删除重试、健康检查或查询失败、36 小时内无成功备份。监控进程自身失败或指标超过 3 分钟未刷新也应告警。

## 备份

冷备份会短暂停止 API、网关、后台、同步、数据库、队列和存储。官网、Nginx 和其他站点保持运行。对象越多，停写时间越长。备份包括 /etc/kerynex、PostgreSQL、NATS 和完整 RustFS 数据目录。Redis 为易失缓存。另行保存发布包、系统账号 UID/GID、证书续期配置及系统环境记录。

在可信的离线机器用 age-keygen 生成身份文件，只把公钥写入主机 /etc/kerynex/backup.env，权限 0600。不要将私钥放进待备份目录或上传到服务主机。将下方占位符替换成自己的公钥。

```ini
AGE_RECIPIENT=<age-public-recipient>
BACKUP_TARGET=external
```

默认要求 /mnt/kerynex-backup 为独立挂载点。没有额外设备时可设为 local，输出至 /var/backups/kerynex。脚本在停服前检查空间，本机选项要求留足估算归档大小、5% 余量和 13 GiB 空间。同盘副本不能防止整盘丢失。请将加密归档和摘要定期转移到外部安全位置并核验，按保留要求轮转。脚本不自动删除旧备份，空间不足会停止生成并报错。

先手工运行一次，完成隔离恢复后再启用每天主机时间 03:30 的定时任务。定时备份默认关闭。

```sh
systemctl start kerynex-backup.service
journalctl -u kerynex-backup.service -n 20
systemctl enable --now kerynex-backup.timer
```

## 独立保存注销清单

快照可能仍含已注销账号。单独保管最新清单，内容仅含账号编号和创建时间。运营方须按注销事件及时更新，恢复前冻结写入再核对。以下命令由受控的管理终端手工执行，使用独立的加密归档目录和接收方。每次生成新的文件，只有导出、加密和完整性校验都成功后才登记为有效版本。备份定时器不会自动完成这些操作。

```bash
set -euo pipefail
umask 077
ledger=$(mktemp "$ARCHIVE/removals.XXXXXXXX")
admin erasures export --config "$LIVE_CONFIG" | age -r "$RECIPIENT" > "$ledger"
sha256sum "$ledger" > "$ledger.sha256"
```

将摘要和版本记录另存至可信位置，定期验证可解密。建议普通快照保留不超过 30 天，按实际政策在所有副本上执行轮转和核销。只要旧快照仍能恢复，就必须保留覆盖其时间范围的最新清单。无法核实清单来源、完整性或时效时保持离线，先核查缺失的注销记录。

## 恢复

在可信隔离 Linux 环境放置同一版 /opt/kerynex/runtime/age、快照脚本、归档及同名 .sha256 文件。先核实归档和摘要来源，预留解压空间。以 root 恢复至全新目录。身份文件保存在该隔离环境，权限 0600。

```sh
./snapshot.sh unpack /srv/kerynex-recovery /mnt/archive/backup.tar.gz.age /secure/offline-identity
```

1. 核对版本、文件权限及数值 UID/GID，保留原数据。解包脚本不会覆盖现有路径或启动服务。
2. 在隔离恢复主机准备同版本程序与专用账号。停止所有 Kerynex 进程。解包目录仅供暂存，不要直接在其中启动服务。将恢复目录中的数据成套放回原有的空路径 `/etc/kerynex`、`/var/lib/kxpg`、`/var/lib/kxnats` 和启用 RustFS 时的 `/var/lib/kxstore`。保持数值 UID/GID 和权限，逐个核对服务账号能否穿过父目录并读写各自的数据目录，不要放宽整个暂存目录的权限。核对 PostgreSQL 大版本和 RustFS 卷的绝对路径。
3. 使用空的专用 Redis。切勿混用其他时间点的缓存、消息队列或存储。依次启动数据库、Redis、NATS、RustFS，保持外部连接和投递关闭。迁移数据库至 000009 或更高版本，确认恢复配置只指向隔离库。核对最新注销清单，使用独立身份解密后重放。`--offline` 只表示操作员已确认隔离。

```bash
set -euo pipefail
age -d -i "$IDENTITY" "$LEDGER" | admin erasures replay --offline --config "$RECOVERY_CONFIG"
```

遇到创建时间不匹配或归属冲突应停止并核实，禁止跳过。成功后在隔离网启动清理和同步进程，保持外部投递关闭。执行 `SELECT stage,count(*) FROM account_erasure GROUP BY stage`，确认所有任务处于 `done`，旧账号无法登录，历史与同步记录无已删正文。

4. 对照数据库文件数量、已用与预留额度、文件校验值和消息引用。使用测试账号验证头像、私聊附件、未授权下载拒绝、发送和重连。通过后再切换经审核的专属 Nginx 配置。若核验失败，保持入口关闭并切回完整原数据。

## 本地回归

使用独立的测试数据库、Redis、NATS、RustFS、测试证书和模型替身。测试环境配置见服务端端到端测试说明。严禁对真实服务运行压测。

```sh
go test ./...
go test -race ./internal/domain/media
go test -tags=e2e -count=1 ./e2etest
go test -tags='e2e pressure' -count=1 -run '^TestMedia(Admission|Pressure)$' ./e2etest
```

压力用例会生成多个合成账号，每轮约 564 MiB 文件，连续四轮。暂存清理前需为双份对象保留空间。设置 KERYNEX_E2E_STORAGE_CA 指向测试证书，并按测试环境提供验证码。容量竞态测试需要 KERYNEX_REACTION_TEST_POSTGRES 指向有临时建库权限的隔离实例。
