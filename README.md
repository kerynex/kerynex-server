<p align="center">
  <img src=".github/kerynex.svg" width="88" height="88" alt="Kerynex">
</p>

<h1 align="center">Kerynex Server</h1>

<p align="center">Run the messaging backend for Kerynex clients. Build the API, WebSocket gateway, sync service, worker and administration tools from one Go module.</p>

<p align="center">English · <a href="README.zh-CN.md">简体中文</a></p>

[Quick start](#quick-start) · [Run the services](#run-the-services) · [Repository guide](#repository-guide) · [Contributing](CONTRIBUTING.md)

## Quick start

**Toolchain** · Go 1.26.2+

Dependency versions are pinned in `go.mod`. To develop against sibling checkouts, create a local workspace here. If it already exists, run only the relevant `go work edit` commands. Keep workspace files untracked.

```sh
go work init .
go work edit -replace=github.com/kerynex/kerynex-proto=../kerynex-proto
go work edit -replace=github.com/kerynex/kerynex-x=../kerynex-x
```

Run the following commands from this repository.

```sh
mkdir -p bin
go build -o bin/ ./cmd/...
./bin/server --help
go test ./...
go test -tags e2e -c -o bin/e2e.test ./e2etest
```

These commands build six executables and a test binary without starting services. Database tests skip when no dedicated connection is configured.
Use Python 3.9+ and Docker Compose v2 to run database integration tests and the end-to-end suite. Both stores default to PostgreSQL. Select `postgres` or `scylla` independently for each store.

```sh
python3 scripts/test-integration.py
python3 scripts/test-integration.py --message scylla --update postgres --codec json
```

Each run creates an internal network with no published ports, generates temporary credentials, starts RustFS and the required databases, and removes its containers and volumes on exit. The first run needs network access to download images and Go dependencies. Three tests that need a real model provider are skipped.

Protobuf is the default. Pass `--codec json` to use JSON. Each run checks the request and response content types and requires at least one successfully decoded response per public RPC. The coverage report lists method paths and success counts without payloads. CI runs both codecs for each storage combination.

## Run the services

1. Prepare a dedicated PostgreSQL database, Redis 7.0 or newer, and NATS with JetStream. Use direct Alibaba Cloud OSS uploads, S3, MinIO or [single-host RustFS](deploy/single/STORAGE.md) for media. Start ScyllaDB only if either store uses it.
2. Start with the [configuration templates](configs/). Supply credentials through local overrides, initialize empty databases and check the advertised gateway address. See the [operations guide in Chinese](docs/DEVELOPMENT.md).
3. Start the API, gateway, sync and worker processes. Check `/healthz` on the API before connecting a client. Initialize and run AgentRoot for agent management.

Manage agents in a direct chat with AgentRoot. Group mentions and group card submissions cannot trigger management actions. Natural language requests and related context go to the configured model provider. Keep credentials out of prompts. New credentials arrive in the direct chat when you create an agent or rotate its token. Protect devices with access to that chat.

The [single-host deployment](deploy/single/README.md) can disable media RPCs with `media.enabled: false` to run without object storage. Enabling [local RustFS](deploy/single/STORAGE.md) adds same-origin HTTPS uploads, storage quotas, cleanup, monitoring and encrypted backup tools. On smaller hosts, reuse PostgreSQL for both stores. Before the first start, add the same settings to `configs/server.docker.local.yaml` and `configs/sync.docker.local.yaml`.

```yaml
storage:
  message: postgres
  update: postgres
```

`message` selects the store for messages and per-user deletions. `update` selects the per-user sync log. Each accepts `postgres` or `scylla` and defaults to `scylla`. Run PostgreSQL migrations for every combination. Changing configuration does not move existing data. See the [upgrade guide in Chinese](docs/DEVELOPMENT.md#存储配置与升级) before switching.

The `log` delivery channel records attempts only. For login tests use isolated test settings or configure real delivery. Keep credentials outside the repository.

When running all processes on one host, assign separate health ports to sync and worker to avoid a conflict with API port 8080. Check both endpoints after startup with the default local ports.

```sh
curl -fsS http://localhost:8080/healthz
curl -fsS http://localhost:8444/healthz
```

## Email and files

See [account deletion, reports and access controls](docs/SAFETY.md) (Chinese) for the migration checklist, moderation commands and retention limits.

Choose SMTP with mandatory TLS or SES for email delivery. Use signed direct uploads with OSS, MinIO or S3. Upgrade clients and server together. See the [configuration and retention guide](docs/MAIL_MEDIA.md) in Chinese.

## Protocols and integration tests

Use Make, Buf CLI, `protoc-gen-go` and `protoc-gen-go-grpc` for interservice changes. Run `make generate` and review `pkg/proto/`. Public APIs live in `kerynex-proto`.

The database tests use `KERYNEX_REACTION_TEST_POSTGRES`. End-to-end tests require isolated services, `KERYNEX_SERVER`, `KERYNEX_GATEWAY` and a temporary six-digit `KERYNEX_E2E_VERIFY_CODE` matching the test server's private `auth.dev_fixed_code`. Keep fixed codes off public servers. Model tests are opt-in with `KERYNEX_E2E_LLM=1`.

PostgreSQL stores delivery budgets. Short-lived verification sessions use Redis. For an existing deployment, pause email and SMS delivery and [import active counters](deploy/single/README.md) before resuming traffic.

## Repository guide

| Path | Purpose |
| --- | --- |
| [`cmd/server/`](cmd/server/) | Client API and internal gRPC service |
| [`cmd/gateway/`](cmd/gateway/) | WebSocket connections |
| [`cmd/sync/`](cmd/sync/) | Message persistence and push routing |
| [`cmd/worker/`](cmd/worker/) | Background work and notifications |
| [`cmd/admin/`](cmd/admin/) | Administration and system agent initialization |
| [`cmd/agentroot/`](cmd/agentroot/) | Agent management service |
| [`internal/domain/`](internal/domain/) | Domain implementations |
| [`proto/interservice/`](proto/interservice/) | Interservice protocols |

## Releases

Push a new stable `vMAJOR.MINOR.PATCH` tag to publish a [GitHub Release](https://github.com/kerynex/kerynex-server/releases) after the [workflow](.github/workflows/verify.yml) passes. The Linux x86_64 archive contains six executables, the license and dependency notices. All eight integration jobs must pass. Provision databases, configuration and runtime dependencies separately using the [deployment guide](deploy/single/README.md).

Check the downloaded file against `SHA256SUMS` or verify its build provenance with the GitHub CLI.

```sh
gh attestation verify ./FILE --repo kerynex/kerynex-server
```

## Community

Project policies and issue forms are in Simplified Chinese.

[Contributing](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Security reporting](SECURITY.md)

## License

CI includes `GO-NOTICES.txt` alongside the Linux binaries. The [single-host build](deploy/single/README.md) writes it under `runtime/` for the packaged server commands, NATS and optional age. Keep the Go module download cache available during packaging. The script verifies module archives against the linked versions and collects their notices. Review the website, RustFS and other non-Go components separately.

The source code and documentation are licensed under the [Mozilla Public License 2.0](LICENSE) (MPL-2.0). Third-party components retain their own licenses.

The license grants no trademark rights to the Kerynex name or logo. Please identify the publisher of any derivative distribution and avoid implying official endorsement.
