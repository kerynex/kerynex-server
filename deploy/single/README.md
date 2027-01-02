# Kerynex 单机部署

适用于已有 Nginx 的 Linux x86-64 主机。网站提供中英文说明和下载入口，聊天使用支持自定义 API 的 Kerynex 客户端。主机无需 Docker。默认使用专用 PostgreSQL 存储消息与同步日志，不安装 ScyllaDB、对象存储、AgentRoot 或模型服务。

需要本机文件直传时，先阅读 [RustFS 单机存储与恢复](STORAGE.md)。已有实例通过独立的升级脚本接入存储。

## 构建发布包

在本地将 `kerynex-server`、`kerynex-x`、`kerynex-proto` 和 `kerynex-site` 放在同一父目录。需要 Go、Buf、Bash、Python 3、Docker、curl、file、tar 和 shasum。Docker 需支持运行 Linux amd64 容器。以下命令在服务端仓库执行，构建过程会下载依赖。脚本不连接目标主机。

```sh
./deploy/single/build.sh /tmp/kerynex-linux-amd64.tar.gz
```

发布包内含五个应用程序、官网 standalone 产物和三个离线运行组件。构建机通过 build-runtime.sh 在隔离环境中编译 [PostgreSQL 16.16](https://www.postgresql.org/ftp/source/v16.16/) 和 [Redis 7.2.17](https://download.redis.io/releases/)，并使用 Go 模块构建 [NATS Server 2.14.7](https://github.com/nats-io/nats-server/tree/v2.14.7)。构建脚本固定上游源码版本，前两项校验下载文件的 SHA-256，NATS 使用 Go 模块校验机制。只有构建机需要编译工具。

使用同名 .sha256 文件核对归档。脚本只支持首次安装。修改域名、迁移已有数据库或更新旧实例前应单独备份和规划。

## 运行前检查

目标机需要 Linux x86-64、glibc 2.31 或更新版本、zlib、systemd、Bash、GNU 基础工具、OpenSSL、curl、iproute、用户管理工具、Nginx 和 Node.js 24。脚本从 /usr/local/bin 和系统标准路径查找已有程序。Nginx 需运行并启用 TLS 和 HTTP 反向代理。目标机不需要 Docker、编译工具或新的包仓库。

官网、RPC 和 WebSocket 共用同一个二级域名。请为主机名配置独立 DNS 记录并提供匹配的受信证书。使用代理或 CDN 时需确认回源地址和 WebSocket 转发。脚本不会修改 DNS 或签发证书。若存在 /etc/nginx/conf.d/zz-kerynex-tls.conf，只允许接管与 render.sh 生成的 placeholder.conf 完全一致的专属占位配置。原文件保存在 /etc/kerynex/nginx.placeholder，公开检查失败或执行 stop.sh 时恢复。HTTP 验证目录固定为 /var/lib/kerynex-acme，使用此目录的 Certbot webroot 可继续自动续期。

| 组件 | 地址或文件 |
| --- | --- |
| 既有 Nginx | 80、443，http 配置加载 /etc/nginx/conf.d/*.conf |
| TLS 证书与私钥 | /etc/kerynex-tls/域名/fullchain.pem 和 privkey.pem |
| 双语官网 | localhost 3000，Node 按 IPv4 优先解析，保留本地语言重写 |
| API 与 WebSocket | 回环 8080、8444，共用网站域名，RPC 使用 /api.v1.*，WebSocket 使用 /ws，文档页面保留 /api |
| 同步与后台健康检查 | 回环 8081、8082 |
| 内部 gRPC | 回环 9090 |
| 专用 PostgreSQL、Redis、NATS | 回环 5432、6379、4222 |

检查已有虚拟主机、SELinux 的反代权限、443 访问策略、剩余带宽和备份策略。不要为部署关闭系统保护。保留原站点配置副本。检查命令要求至少 1300 MiB 可用内存和 20 GiB 根盘空闲，并检查端口、同名用户、服务和文件冲突。它还会校验离线组件、TLS 主机名、信任链、证书有效期与公私钥匹配情况。临时配置退出时删除。此模式不安装依赖或服务。

在目标机以 root 从**已校验并解压的发布包**执行，示例域名需替换为已配置的实际域名。

```sh
./install.sh --check kerynex.example.org
```

预检从渲染后的站点配置提取共享限流区，同时检查已启用的域名、通配符和限流区。只有已逐字核验的临时站点可豁免自身域名检查。Nginx 的运行配置仍须通过原生语法检查。正则表达式、动态域名和由变量构造的名称需按实际路由另外核对。

接管上述临时站点时，`--apply` 在创建用户和写入数据前额外测试 HTTP 验证路径。验证根目录和已有下级目录须由 root 管理，不能是软链接或允许组和其他用户写入。Nginx 工作进程需要目录的遍历权限。脚本仅新建缺失的验证子目录和随机探测文件，读取后移除自己创建的文件和空目录，不改已有权限。也可在安装前后单独执行下列命令。

```sh
./check-acme.sh kerynex.example.org
```

探测只通过本机 80 端口访问站点，不验证公网 DNS、证书机构可达性或续期定时器。使用其他验证方式且没有临时占位站点时，安装脚本不会要求此目录。

## 首次安装

以下命令会在目标机创建系统账号和运行目录，自动安装私有依赖，创建数据库，执行迁移、启动八个服务并安装独立的 Nginx 虚拟主机。通过检查后才会设置开机启动。

```sh
./install.sh --apply kerynex.example.org
```

- 依赖安装在 /opt/kerynex/runtime 下，PostgreSQL 使用独立的 pgsql 子目录。脚本先检查 runtime/SHA256SUMS 和版本，再在同一文件系统暂存并复核，拒绝覆盖已有目录。安装时不运行 DNF、联网下载、替换系统库或启动系统默认数据库。更新组件时请另外规划数据备份和版本升级。
- 配置生成器 render.sh 每次生成新的随机凭据。真实配置在 /etc/kerynex，程序在 /opt/kerynex，服务名均以 kerynex- 开头。开机及备份后恢复时，PostgreSQL 和本机 RustFS 单元分别等待本地数据库可接受连接和存储健康检查通过，再完成启动。不要将渲染目录放进仓库或发布包。不要用新生成的凭据覆盖现有数据库配置。
- 数据目录为 /var/lib/kxpg、/var/lib/kxnats 和 /var/lib/kxredis。Redis 用作易失缓存，重启后用户需重新登录。PostgreSQL 使用 64 MiB 共享缓冲区，24 个连接，API、同步、网关连接池上限依次为 6、4、3。后台未启用 FCM，不创建连接池。
- 首次安装失败时检查失败的单元和日志。若公开入口检查失败，脚本撤回新增的 Nginx 配置，保留本机进程和数据便于排查。勿重复执行安装覆盖数据。
- 官网按来源 IP 分开限制页面和静态文件。页面、预取、图片转换和版本清单共用每秒 8 次、突发 40 次的额度。Next.js 的 `/_next/static/` 和模板中列出的公开文件使用独立额度，每秒 40 次，突发前 40 次不延迟，超出部分排队，突发超过 100 次返回 429。新增静态文件时同时更新 `nginx.conf.in` 和 `test-nginx.sh`，不要按扩展名放宽任意路径。
- 专用域名开放密码登录和管理、设备、资料、联系人、群组、Agent、卡片、流式消息、会话与同步接口。保留服务端鉴权、权限检查和入口限流。不要转发内部端口。
- 在 GetClientConfig 的响应头中用 `Kerynex-Disabled-Features` 声明不可用能力，取值为逗号分隔的 `verification`、`media`、`push`。缺少该头时兼容完整服务。功能开关只控制客户端入口，实际访问权限由网关和服务端决定。
- 默认使用邮箱和密码登录。验证码投递为 log 模式，只记录发送尝试。注册和找回密码入口关闭。接入真实邮件或短信渠道并验证限流后，才能开放对应 RPC。线上禁用开发固定码。
- 附件与头像上传需要对象存储和下载地址，Android 离线推送需要配置 FCM。部署依赖后同步调整服务配置、Nginx 路由、能力响应头、请求大小和冒烟测试。Agent 接口不包含推理服务，需要另外运行 Agent 程序。

## 可选邮件与直传

[邮箱与文件配置](../../docs/MAIL_MEDIA.md)列出了两个私有配置片段的格式。生成配置时按需传入环境变量 `KERYNEX_SMTP_YAML`、`KERYNEX_OSS_YAML` 与 `KERYNEX_MEDIA_BASE_URL`。渲染器会同步生成服务配置、Nginx 白名单和功能响应头。运行冒烟检查时使用相同的开关。未提供片段时保持原配置。只渲染到新的私有目录，已有实例勿用整套新配置覆盖原有凭据。

MinIO 和 S3 共用 `KERYNEX_S3_YAML`，指向只包含 `minio` 节点下字段的私有文件。设置 `KERYNEX_S3_ENDPOINT` 为客户端可访问的存储主机名，`KERYNEX_MEDIA_BASE_URL` 为含桶路径的头像 HTTPS 基址。MinIO 默认使用路径模式，AWS S3 使用 `KERYNEX_S3_PATH_STYLE=false` 和对应的桶域名作为头像基址。此模式与 `KERYNEX_OSS_YAML` 互斥。脚本只生成连接配置，不安装存储服务或修改其他站点。

## 初始账号与验证

为每位参与者创建独立的合成账号。名称为 4 至 20 个小写字母或数字，首位为字母。登录邮箱为名称加 @example.invalid。使用密码管理器生成 16 至 72 字节且含大小写字母和数字的独立密码，通过 Bash 隐藏输入，勿将密码写入参数、脚本或共享日志。

```bash
read -r -s -p 'Account password ' account_password
printf '\n'
printf '%s\n' "$account_password" | runuser -u kxapp -- /opt/kerynex/bin/admin create-demo-user visitor01
unset account_password
./smoke.sh kerynex.example.org
```

用两个测试账号分别登录，确认添加好友、双向收发、WebSocket 升级和重连补拉。smoke.sh 通过本机 443 和真实 TLS 域名检查页面、健康状态与公开接口边界，不依赖公网解析，仍需另行检查外部网络可达性。

## 容量与回退

Nginx 将此域名的 WebSocket 并发限制为 20，发送请求和工作区请求各自平均限制为每秒 5 次，各允许短时突发 10 次。输入状态、送达和已读回执及其设置使用独立的每 IP 每秒 20 次限额，允许突发 40 次。工作区和活动请求不会占用消息发送额度。这些是入口限制，无法替代负载测试。Redis 数据上限 48 MiB，JetStream 内存和文件存储分别为 160 MiB 和 2 GiB。建议保留至少 400 MiB 可用内存和 10 GiB 空闲磁盘。监测数据库、队列、日志及既有站点。启用媒体后自动清理暂存及过期无引用文件。单机没有高可用保障，请配置备份和数据保留策略。

需要撤回本次安装时，在同一解压目录执行以下命令。脚本只撤回未修改的专属 Nginx 配置并停用本项目服务，保留用户、数据库、凭据和文件。它不还原数据迁移。若虚拟主机已被人工修改，先核对差异。

```sh
./stop.sh --apply
```

## 验证码额度

登录、注册和找回密码共用验证码额度。单个邮箱或手机号每 60 秒可申请一次，按 UTC 自然日最多 10 次。同一来源 IP 从首次计数起 600 秒内最多 20 次，全局每天最多 1,000 次。共享出口的用户会共用 IP 额度。服务商实际限制可能更低。发送失败时只对当前收件人退回本次占用，来源和全局额度仍计入尝试。

PostgreSQL 保存计数、过期时间与用途分隔的摘要。摘要仍应视作敏感数据。验证码、会话和找回密码凭据留在 Redis，重启后可能需要重新申请。数据库不可用时拒绝发信。过期记录每十分钟清理一次。使用单机存储监控时，私有指标包含当天尝试次数、触顶来源数、逾期未清理记录数和表大小。达到每日上限的 90% 或清理延迟超过 30 分钟会告警。
