# Kerynex Server 本地运行指南

[返回项目首页](../README.zh-CN.md) · [安全报告](../SECURITY.md)

如果只想修改代码和运行普通单元测试，先按首页构建即可。下列步骤用于连接客户端或运行集成测试。命令均从 `kerynex-server` 根目录执行。

## 1. 准备隔离环境

为开发环境准备独立的 PostgreSQL、Redis 和启用 JetStream 的 NATS。启用媒体时还要提供兼容 S3 的存储。若任一存储项选择 ScyllaDB，还需准备独立的 ScyllaDB 键空间。使用空数据库，媒体测试请使用专用存储桶。模板中的容器主机名需要在运行进程所在网络中可解析。直接在本机运行时，请将它们覆盖为实际可达的地址。

| 进程 | 配置模板 | 直接在同一台机器上运行时的建议 |
| --- | --- | --- |
| API | [server](../configs/server.docker.yaml) | 保留 HTTP 8080 和内部 gRPC 9090 |
| WebSocket | [gateway](../configs/gateway.docker.yaml) | 保留 8444，核对客户端使用的路径 |
| 消息同步 | [sync](../configs/sync.docker.yaml) | 将 `health.port` 改为 8081 |
| 后台任务 | [worker](../configs/worker.docker.yaml) | 将 `health.port` 改为 8082 |
| 智能体管理 | [agentroot](../configs/agentroot.docker.yaml) | 使用 9100，另配 API、gRPC、网关与模型服务地址 |

API、同步和后台任务的模板都使用 8080。独立容器可以复用容器内端口。只在本机调试时，把监听地址和宿主机端口绑定到回环接口，不要向公网开放内部管理服务。

## 2. 配置服务

加载 `configs/server.docker.yaml` 时，配置加载器会合并同目录的 `server.docker.local.yaml`。其他进程同理。单独填写需要覆盖的字段，并限制私有文件的读取权限。真实凭据只写入私有覆盖文件。确认每个使用 PostgreSQL 的进程都能连接同一开发数据库。

若网关直接监听本机 8444，可以在 API 的本地覆盖文件中加入以下内容。

```yaml
client:
  gateway_ws_url: "ws://localhost:8444/ws"
```

模板中的 `18444` 适用于宿主机端口映射。对手机、模拟器或另一台电脑，服务返回的网关地址与媒体地址都必须从客户端可访问。

- 在私有配置中补充数据库认证、对象存储凭据及需要的推送或模型设置。不要把签名链接或令牌写进公开示例。
- 默认 `log` 通道仅记录发送尝试，既不发送消息，也不输出收件人或验证码。需要实际投递时请配置短信或邮件服务。
- 对外服务应保持 `auth.dev_fixed_code` 为空，并保持限流和 Webhook 地址校验开启。

### 存储配置与升级

在 `configs/server.docker.local.yaml` 和 `configs/sync.docker.local.yaml` 中使用相同的配置。官网演示建议使用以下组合，可省去 ScyllaDB 实例，两个进程均不会连接 ScyllaDB。

```yaml
storage:
  message: postgres
  update: postgres
```

| `storage.message` | `storage.update` | 消息与个人删除记录 | 用户同步日志 |
| --- | --- | --- | --- |
| `postgres` | `postgres` | PostgreSQL | PostgreSQL |
| `postgres` | `scylla` | PostgreSQL | ScyllaDB |
| `scylla` | `postgres` | ScyllaDB | PostgreSQL |
| `scylla` | `scylla` | ScyllaDB | ScyllaDB |

每个省略的选项独立默认为 `scylla`。账号和会话始终使用 PostgreSQL。两个进程必须指向同一个 PostgreSQL 数据库，启用 ScyllaDB 时也必须使用同一集群和键空间。

所有组合都要先执行第 3 节的 PostgreSQL 迁移。空库首次启动 API 或同步进程时，服务会把组合登记到 `storage_backends`。以后启动时如配置与登记值不同，进程将拒绝启动。该检查只核对后端类型，无法识别连错数据库或键空间。

升级前先备份数据。两种后端都由 PostgreSQL 预留会话消息编号，发送失败会留下空号。同步日志拒绝重复序号。服务不支持在线切换存储后端。已有实例更换后端需单独安排停写、排空队列并停止相关进程。按需迁移 `messages` 和 `user_message_deltas`、或 `user_updates`，核对记录数、每个会话最大消息 ID、每个用户最大同步序号及抽样内容。验证通过后再同步调整登记值与两个进程的配置。若切换后已有写入，回滚前还要同步增量。

### 关闭媒体服务

只测试文字聊天时，在 API 的本地覆盖配置中加入以下设置。

```yaml
media:
  enabled: false
```

该模式跳过对象存储校验、客户端初始化、建桶和签名器，并且不注册 MediaService，相关请求返回 HTTP 404。省略该配置默认启用媒体。`minio.ensure_bucket: false` 仅跳过启动时的建桶检查，仍需提供对象存储。部署示例见[单机运行指南](../deploy/single/README.md)。

### 使用 Docker 镜像

构建上下文是包含三个同级 Go 项目的父目录。以下命令只构建 API 镜像。

```sh
docker build -f build/Dockerfile --build-arg SERVICE=server -t kerynex-server:local ..
```

镜像不包含配置。默认入口读取 `/app/configs/config.yaml`，请将所选模板以只读方式挂载到该位置，再将私有覆盖文件挂载到 `/app/configs/config.local.yaml`。也可以通过 `--config` 指向一份独立准备的完整配置。

## 3. 初始化空库

确认数据库连接指向新建的开发库后，再执行迁移。下面第一条命令只执行 PostgreSQL 迁移，完成后退出。

```sh
./bin/server --config configs/server.docker.yaml --migrate-postgres
```

仅当至少一项选择 `scylla` 时，才需要用 `cqlsh` 初始化对应的空键空间。下面的命令连接本机默认端口上的开发实例。

```sh
cqlsh -f db/scylla/init.cql
cqlsh -k kerynex -f db/scylla/migrations/000001_init.up.cql
cqlsh -k kerynex -f db/scylla/migrations/000002_threads.up.cql
```

[ScyllaDB 初始化文件](../db/scylla/init.cql) 创建键空间，[建表脚本](../db/scylla/migrations/000001_init.up.cql) 创建表和视图。不要在已有数据的集群上直接套用这套空库流程。

### 从 v0.4.0 升级至 v0.5.0

1. 核对目标库和当前迁移版本，备份 PostgreSQL，暂停写入并停止旧进程。使用 v0.5.0 的 `server --config <配置路径> --migrate-postgres`。所有消息和同步日志组合都需要这一步，ScyllaDB 无新增迁移。
2. 执行 `SELECT version, dirty FROM public.schema_migrations`，确认版本 10 且 dirty 为 false。新表保存个人标记、草稿和邀请摘要。在线共享默认关闭。
3. 使用配套的单机代理模板放行新增的 WorkspaceService 和 GroupService 路径，更新服务并测试转发、管理员权限、草稿版本冲突和关闭在线共享。旧服务无法响应新增接口。
4. 如需回退，先暂停新写入。恢复数据库备份会丢失备份后的修改，执行降级脚本会移除个人标记、草稿、关键词、在线共享设置和群邀请。回退至不识别管理员角色的旧版本前，先用 v0.5.0 取消管理员授权。

### 从 v0.3.0 升级至 v0.4.0

1. 记录当前程序、配置与数据库版本，先演练恢复。暂停写入，排空队列，停止旧服务，备份 PostgreSQL、使用中的 ScyllaDB 和附件。单机初始化脚本只用于空环境。请保留现有凭据和存储组合。
2. 在核实配置指向目标库后，使用 v0.4.0 的 `server --config <配置路径> --migrate-postgres` 执行尚未应用的迁移。所有存储组合都需要 PostgreSQL。版本 2 到 9 新增安全工单、注销清理、授权、任务、记忆、回执和活动状态。已有 v0.3.0 话题索引的 ScyllaDB 无需重复执行 CQL。检查 `SELECT version, dirty FROM public.schema_migrations` 返回一行，版本为 9，且 dirty 为 false。
3. 同步升级各服务进程和站点，再开放客户端。核验消息收发、话题、输入状态和已读分享开关。两项分享默认开启。用隔离账号确认 Agent 只能读取授权内容，撤权后访问停止。启用工单和注销前，按[运营说明](SAFETY.md)核对邮件、备份和复核流程。
4. 若尚未恢复写入，可停服并恢复同一时间点的旧版程序、配置和备份。若已有新写入，先隔离流量、保存增量，核对撤权和独立注销清单。直接回退会丢失新数据，还可能恢复旧版 Agent 自动投递行为。完成数据和授权复核后再开放。

### 已有消息库的话题索引

升级前备份数据库，暂停写入并确认消息队列已消费完成，停止旧版服务。不要混用不同版本的写入程序。等待发送回执缓存过期后再恢复流量。

1. 所有组合都执行 PostgreSQL 迁移。第二次迁移会在一个事务中按会话回填根消息，建立索引并检查父子顺序。如有缺失或成环的父消息，迁移失败并回滚。先核对数据完整性再重试。
2. 使用 ScyllaDB 时按顺序应用尚未执行的 CQL 迁移。已完成初始化的库只执行 `000002_threads.up.cql` 一次。等待各节点的 `messages_by_thread` 视图构建完成。
3. 仅当消息保存在 ScyllaDB 时，执行下方命令。它只读取消息编号和关系字段，按会话从小到大回填，遇到无效关系时停止。修正数据后可重跑，第二次完整运行应报告新增 0 条。

```sh
./bin/sync --config configs/sync.docker.yaml --backfill-threads
```

启动服务前核对嵌套回复的根 ID、分支分页和会话隔离。旧同步事件缺少根 ID 时，客户端通过已有的完整同步流程重取历史。回滚要恢复配套的服务和数据快照，不能只切换二进制。

## 4. 启动与检查

准备好上面的网络和本地覆盖文件后，在四个终端中分别运行一条命令。

```sh
./bin/server --config configs/server.docker.yaml
./bin/gateway --config configs/gateway.docker.yaml
./bin/sync --config configs/sync.docker.yaml
./bin/worker --config configs/worker.docker.yaml
```

默认本机端口下，可检查以下两个入口。健康检查通过只表示进程可响应，登录、消息收发和媒体下载仍需分别验证。

```sh
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8444/healthz
```

需要 AgentRoot 时，在 API 启动后使用 `./bin/admin init-agentroot --help` 查看初始化参数。实际初始化会写入数据并向终端输出敏感凭据，请在私密终端执行，不要录屏或重定向到共享日志。将所需值保存在私有配置中，确认模型及平台地址后运行 `./bin/agentroot --config configs/agentroot.docker.yaml`。

## 5. 运行集成测试

### 数据库事务与迁移

仅在专用 PostgreSQL 测试库上设置 `KERYNEX_REACTION_TEST_POSTGRES`。测试进程需要创建和清理独立 schema 的权限。不提供连接时，相关用例会跳过。

```sh
go test -count=1 ./db/postgres ./internal/domain/message
```

### 存储契约与性能测试

使用已初始化的独立空测试库，确认同步配置只指向测试环境。以下命令会登记后端、写入合成数据并保留记录供核对。每次换组合都要另建测试库和所需的键空间。测试结束后销毁专用测试环境。

```sh
export KERYNEX_STORAGE_TEST_CONFIG="$PWD/configs/sync.docker.yaml"
go test -tags storageintegration -count=1 ./internal/storage
go test -tags storageintegration -run '^$' -bench '^BenchmarkStorage$' -benchtime=2048x -count=3 -cpu=4 -timeout 6m ./internal/storage
unset KERYNEX_STORAGE_TEST_CONFIG
```

基准测试通过服务端的实际存储接口读写 64 个会话和用户，消息文本为 512 字节。比较时保持相同的资源限制、并发数和数据规模。输出的 `p50-us`、`p95-us` 以微秒为单位，历史与差量查询每次读取 50 条。结果不包含网络入口、消息队列及群发开销。

### 端到端测试

完整测试需要启用媒体。关闭媒体时在测试命令中增加 `-skip "^TestMedia_"`。完整测试会注册用户、创建消息、上传媒体并查找 AgentRoot。请先启动隔离实例和系统智能体。使用以下环境变量配置测试进程。

| 变量 | 用途 |
| --- | --- |
| `KERYNEX_SERVER` | API 基地址，例如 `http://localhost:8080` |
| `KERYNEX_GATEWAY` | 网关基地址，例如 `ws://localhost:8444`，不含 `/ws` |
| `KERYNEX_E2E_VERIFY_CODE` | 与隔离实例中 `auth.dev_fixed_code` 相同的临时六位数字字符串 |
| `KERYNEX_E2E_LLM` | 仅在已配置测试模型且允许该调用时设为 `1` |

每次测试使用新生成的临时验证码，保留前导零。用私有覆盖文件设置服务端值，重启测试服务使其生效。并发用例需要足够的请求配额，必要时只在隔离环境的私有覆盖文件中调整 `rate_limit.disabled`。外部模型调用可能产生费用。

```sh
go test -tags e2e -count=1 -timeout 5m ./e2etest
```

若要对比实际聊天延迟，在完整测试环境上单独执行下面的命令。每轮使用新的单聊会话和已连接的 WebSocket，先预热 32 条，再串行发送 256 条 512 字节文本。计时从调用发送接口开始，到接收端读出匹配的消息为止。输出的 P50 和 P95 以微秒为单位，不包含连接建立或客户端渲染。该测试需要专用实例并会保留测试消息。

```sh
go test -tags e2e,storageperf -run '^TestStorageDelivery$' -count=3 -v -timeout 2m ./e2etest
```

测试完成后，移除测试专用覆盖项，清除临时环境变量并停止测试服务。切勿将测试配置沿用到公开实例。

## 验证码与额度回归

在独立的 PostgreSQL 和 Redis 测试实例上设置 `KERYNEX_REACTION_TEST_POSTGRES` 与 `KERYNEX_TEST_REDIS`，测试会创建临时数据库并使用 Redis 的 12 号库。禁止指向线上实例。运行 `go test -race -count=1 ./db/postgres ./internal/domain/auth` 可验证额度并发、失败退款、跨日清理和迁移回退保护。固定验证码只用于隔离开发环境，不可与真实发信渠道共用。普通集成流程还会在每种存储组合上执行额度数据库用例。单机部署请阅读[部署指南](../deploy/single/README.md)。

## 个人跟进与站内提醒

升级前备份 PostgreSQL，暂停旧 worker，使用新版本的 `server --migrate-postgres` 将版本 10 升至 11。确认迁移状态干净，再加载部署模板中的 WorkspaceService 路由并启动匹配版本的 API 和 worker。四种消息与同步存储组合均使用该 PostgreSQL 迁移。回退前停写，恢复同一时间点的数据库、二进制和路由。向下迁移会删除跟进、幂等记录及回帖回执。

沿用现有 worker，每 10 秒领取到期记录，每批至多 128 条，满批后间隔 200 毫秒。重启会补领。按账号查询列表时检查会话成员、静音和消息可见性。监测未领取且已到期的数量、最早到期时间和扫描错误。无需额外定时服务。禁止记录访问令牌、原文或提案。

写操作按账号和请求 UUID 去重，保留至少 24 小时。同一 UUID 只可重试原参数。聊天回复按任务保留发送凭证，确认发送前复查来源、授权及任务版本。API 每 3 秒检查待核对回执，先根据会话、保留编号、发送者、客户端编号和原消息核对存储。未查到记录时，仅在确认后 90 秒内复核任务、版本和授权并使用同一编号重试。之后仅查询投递结果，24 小时后仍不确定的记录保留供人工核对。监测 follow_up_posts 中 message_id 为零的数量及最早创建时间。请勿清除凭证重发。
