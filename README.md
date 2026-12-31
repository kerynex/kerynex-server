<p align="center">
  <img src=".github/kerynex.svg" width="88" height="88" alt="Kerynex">
</p>

<h1 align="center">Kerynex Server</h1>

<p align="center">为 Kerynex 客户端提供登录、消息收发和多设备同步。可以单独构建各个进程，再按需启动网关、后台任务和智能体管理服务。</p>

<p align="center">简体中文 · <a href="README.en.md">English</a></p>

[快速开始](#快速开始) · [本地运行](#运行服务) · [源码导览](#源码导览) · [贡献指南](CONTRIBUTING.md)

## 快速开始

**开发环境** · Go 1.26.2+

依赖版本由 `go.mod` 指定。跨仓库开发时，将依赖仓库放在同级目录，在当前仓库创建本地工作区。已有工作区只需执行对应的 `go work edit` 命令。工作区文件不提交。

```sh
go work init .
go work edit -replace=github.com/kerynex/kerynex-proto=../kerynex-proto
go work edit -replace=github.com/kerynex/kerynex-x=../kerynex-x
```

在当前仓库执行以下命令。

```sh
mkdir -p bin
go build -o bin/ ./cmd/...
./bin/server --help
go test ./...
go test -tags e2e -c -o bin/e2e.test ./e2etest
```

这组命令会生成六个程序和一个测试程序。编译不会启动服务。需要专用数据库的用例在未提供连接时会跳过。
使用 Python 3.9+ 和 Docker Compose v2 运行数据库集成测试与端到端测试。默认消息和同步日志都写入 PostgreSQL。两个参数可以独立指定为 `postgres` 或 `scylla`。

```sh
python3 scripts/test-integration.py
python3 scripts/test-integration.py --message scylla --update postgres --codec json
```

脚本为每次运行创建独立的内部网络，不发布主机端口。它会生成临时测试凭据、启动 RustFS 和必要的数据库，结束后删除测试容器及卷。首次运行需要下载镜像和 Go 依赖。三项依赖真实模型的用例会跳过。

默认使用 Protobuf。传入 `--codec json` 可改用 JSON。每轮都会核对请求与响应的编码，并要求每个公开 RPC 至少有一次成功解码的响应。日志只记录方法路径与成功次数，不记录请求或响应内容。CI 对每种存储组合分别运行两种编码。

## 运行服务

1. 准备独立的 PostgreSQL、Redis 7.0 或更高版本和启用 JetStream 的 NATS。启用媒体时可选阿里云 OSS、S3、MinIO 或 RustFS，均使用客户端直传。仅在消息或同步日志选择 ScyllaDB 时准备该服务。
2. 在 [配置目录](configs/) 找到每个进程的模板。按 [本地运行指南](docs/DEVELOPMENT.md) 提供凭据、初始化空库并核对网关地址。
3. 启动 API、网关、同步和后台进程。确认 API 和网关就绪后再连接客户端。涉及智能体管理时还需初始化并启动 AgentRoot。

请在与 AgentRoot 的私聊中管理智能体。群聊提及和群聊中的卡片提交不会触发管理操作。自然语言请求和相关上下文会发送给所配置的模型服务，请勿粘贴凭据。创建智能体和重置令牌时，凭据会直接发到私聊中，请保护好能访问该会话的设备。

[单机部署](deploy/single/README.md)使用 `media.enabled: false` 关闭媒体接口，无需对象存储。启用[本地 RustFS](deploy/single/STORAGE.md)后可通过同域 HTTPS 直传，支持配额、清理、监控与加密备份。单机部署可复用 PostgreSQL 存储消息和同步日志。首次启动前，在 `configs/server.docker.local.yaml` 和 `configs/sync.docker.local.yaml` 中写入相同的设置。

```yaml
storage:
  message: postgres
  update: postgres
```

`message` 控制消息和个人删除记录，`update` 控制用户同步日志。两项可分别选择 `postgres` 或 `scylla`，默认均为 `scylla`。所有组合均需执行 PostgreSQL 迁移。已有数据的实例请先阅读[存储配置与升级](docs/DEVELOPMENT.md#存储配置与升级)，更改配置不会搬迁数据。

模板中的 `log` 通道只记录发送尝试。登录测试需要独立的测试配置或已配置的实际通知通道。不要把数据库、存储和推送凭据写入仓库。

若所有进程都在同一台主机运行，先为同步和后台任务分配不同的健康检查端口，避免与 API 的 8080 冲突。启动后，按默认端口分别检查 API 和网关。

```sh
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8444/healthz
```

## 邮箱与文件

[账号、举报与授权运维](docs/SAFETY.md)说明上线前检查、管理员处理工单和复核申诉的步骤，以及账号注销和 Agent 授权的边界。

[邮箱和文件配置](docs/MAIL_MEDIA.md)介绍 SMTP、SES、OSS 直传、S3 和 MinIO 的选择、权限边界与自动清理。单机模式可按需独立启用邮件和文件。使用外部对象存储时无需新增本地进程。

## 协议与集成测试

更新服务间协议需要 Make、Buf CLI、`protoc-gen-go` 和 `protoc-gen-go-grpc`。执行 `make generate` 后检查 `pkg/proto/` 的变化。公共 API 定义由 `kerynex-proto` 维护。

数据库用例通过 `KERYNEX_REACTION_TEST_POSTGRES` 连接专用测试库。端到端测试需要隔离的服务实例、`KERYNEX_SERVER`、`KERYNEX_GATEWAY` 和与测试实例一致的临时 `KERYNEX_E2E_VERIFY_CODE`。公网服务禁用固定验证码。模型测试需显式设置 `KERYNEX_E2E_LLM=1`。详见[本地运行指南](docs/DEVELOPMENT.md)。

验证码额度由 PostgreSQL 保存，Redis 管理短期验证会话。已有部署启用真实邮件或短信时，请先按[升级步骤](deploy/single/README.md)迁移正在生效的额度。

## 源码导览

| 路径 | 用途 |
| --- | --- |
| [`cmd/server/`](cmd/server/) | 客户端 API 和内部 gRPC 服务 |
| [`cmd/gateway/`](cmd/gateway/) | WebSocket 连接 |
| [`cmd/sync/`](cmd/sync/) | 消息持久化和推送路由 |
| [`cmd/worker/`](cmd/worker/) | 后台任务及通知 |
| [`cmd/admin/`](cmd/admin/) | 管理命令和系统智能体初始化 |
| [`cmd/agentroot/`](cmd/agentroot/) | 智能体管理服务 |
| [`internal/domain/`](internal/domain/) | 按业务领域组织的实现 |
| [`proto/interservice/`](proto/interservice/) | 服务间协议定义 |

## 版本发布

维护者推送新的稳定标签 `vMAJOR.MINOR.PATCH` 后，[工作流](.github/workflows/verify.yml)会在检查通过后创建 [GitHub Release](https://github.com/kerynex/kerynex-server/releases)。服务端通过两种存储后端和两种编码的八组集成测试后，发布 Linux x86_64 压缩包，包含六个程序、许可证和依赖声明。数据库、配置与运行环境按[单机部署指南](deploy/single/README.md)另行准备。

下载后可对照 `SHA256SUMS` 检查文件，或用下面的命令验证构建来源。

```sh
gh attestation verify ./FILE --repo kerynex/kerynex-server
```

## 参与项目

[贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) · [安全报告](SECURITY.md)

## 许可证

CI 会将 `GO-NOTICES.txt` 与 Linux 程序一起归档。[单机构建](deploy/single/README.md)把这份文件放在 `runtime/` 下，包含实际打包的服务端程序、NATS 和可选的 age。构建需要保留 Go 模块下载缓存。脚本按程序记录的模块版本核验源码包摘要，收集第三方声明。网站、RustFS 及其他非 Go 组件需分别核对。

项目源码和文档采用 [Mozilla Public License 2.0](LICENSE)（MPL-2.0）。第三方组件遵循各自的许可证。

许可证不授予 Kerynex 名称或标志的商标权。发布衍生版本时，请清楚标明发布者，避免暗示获得官方认可。
