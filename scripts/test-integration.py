#!/usr/bin/env python3
"""Run database and E2E tests in a disposable, private Compose project."""

import argparse
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
IMAGES = {
    "postgres": "postgres@sha256:57c72fd2a128e416c7fcc499958864df5301e940bca0a56f58fddf30ffc07777",
    "redis": "redis@sha256:e7723ff73d963f5cc6d9c4643ea3d989527a402a319239054e9472a7fb9219a2",
    "nats": "nats@sha256:b83efabe3e7def1e0a4a31ec6e078999bb17c80363f881df35edc70fcb6bb927",
    "minio": "rustfs/rustfs@sha256:2b7ab5b97481d4670de29826b09999ec809ad94e1825cec39642023477742620",
    "scylladb": "scylladb/scylla@sha256:500bee6112c49bac6d5cd23b56bbd9edc6a9f389c3f41b8910563c8565876be5",
}
PROGRAMS = ("server", "sync", "gateway", "worker", "agentroot")
DB_TESTS = {
    "postgres": ["TestMigrateFreshAndRepeat", "TestThreadMigration", "TestRejectUntrackedDatabase", "TestRejectIncompleteDatabase", "TestRejectDirtyDatabase", "TestActiveBudgetPreventsRollback", "TestSequenceRollbackRequiresDrainedPreview"],
    "gateway": ["TestConnectionLease"],
    "auth": ["TestLoginBoundaries", "TestConcurrentLoginRefreshRemoval", "TestConcurrentCodeReservationAndConsumption", "TestVerificationBudgetWindows", "TestConcurrentBudgetBoundaries", "TestVerificationBudgetFailure"],
    "media": ["TestCapacityLifecycle", "TestMediaBudgets"],
    "message": ["TestInviteLifecycle", "TestCaseRetention", "TestReminderClaims", "TestDeletionReceipt", "TestSendReservation", "TestReactionTransactions", "TestGroupReactionMembership", "TestReactionFanoutFailureRollsBack"],
}
SKIPS = {
    "TestAgentRoot_LLM_CreateAgent",
    "TestAgentRoot_LLM_ListAgents",
    "TestAgentRoot_LLM_HelpFallback",
}


def build(work):
    machine = subprocess.check_output(["docker", "info", "--format", "{{.Architecture}}"], text=True).strip()
    arch = {"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[machine]
    env = dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="0")

    def go(*args):
        subprocess.run(["go", *args], cwd=ROOT, env=env, check=True)

    (work / "bin").mkdir()
    go("build", "-mod=readonly", "-buildvcs=false", "-o", str(work / "bin") + "/", "./cmd/...")
    go("test", "-mod=readonly", "-tags=e2e", "-c", "-o", str(work / "bin/e2e"), "./e2etest")
    go("test", "-mod=readonly", "-tags=storageintegration", "-c", "-o", str(work / "bin/storage"), "./internal/storage")
    for pkg in DB_TESTS:
        source = "db/postgres" if pkg == "postgres" else "internal/domain/" + pkg
        (work / "bin" / source).mkdir(parents=True)
        go("test", "-mod=readonly", "-c", "-o", str(work / "bin" / (pkg + ".test")), "./" + source)
    shutil.copytree(ROOT / "db/postgres/migrations", work / "bin/db/postgres/migrations")


def configure(work, message, update, codec):
    pg, access, secret = secrets.token_hex(16), secrets.token_hex(8), secrets.token_hex(16)
    code = str(100000 + secrets.randbelow(900000))
    cfg = work / "config"
    cfg.mkdir()
    for name in PROGRAMS:
        text = (ROOT / f"configs/{name}.docker.yaml").read_text()
        for old, new in [
            ('user: "kerynex"\n  password: ""', f'user: "kerynex"\n  password: "{pg}"'),
            ("message: scylla", "message: " + message),
            ("update: scylla", "update: " + update),
            ("localhost:9000", "minio:9000"),
            ('access_key: ""', f'access_key: "{access}"'),
            ('secret_key: ""', f'secret_key: "{secret}"'),
            ('dev_fixed_code: ""', f'dev_fixed_code: "{code}"'),
            ("disabled: false", "disabled: true"),
            ("skip_url_validation: false", "skip_url_validation: true"),
            ('api_key: ""', f'api_key: "{secrets.token_hex(16)}"'),
        ]:
            text = text.replace(old, new)
        (cfg / f"{name}.yaml").write_text(text)
    services = {
        "postgres": dict(image=IMAGES["postgres"], environment={
            "POSTGRES_USER": "kerynex", "POSTGRES_DB": "kerynex", "POSTGRES_PASSWORD": pg,
        }),
        "redis": dict(image=IMAGES["redis"]),
        "nats": dict(image=IMAGES["nats"], command=["-js"]),
        "minio": dict(image=IMAGES["minio"], environment={
            "RUSTFS_ACCESS_KEY": access, "RUSTFS_SECRET_KEY": secret,
            "RUSTFS_CONSOLE_ENABLE": "false", "RUSTFS_VOLUMES": "/data",
            "RUSTFS_ADDRESS": ":9000", "RUSTFS_REGION": "us-east-1", "RUSTFS_RUNTIME_WORKER_THREADS": "2",
        }),
    }
    if "scylla" in (message, update):
        services["scylladb"] = dict(image=IMAGES["scylladb"], command=[
            "--smp", "1", "--memory", "1200M", "--overprovisioned", "1",
            "--developer-mode", "1", "--reactor-backend", "epoll",
        ])
    # Override the entrypoint for the statically linked programs and the test shell.
    for name in PROGRAMS:
        services[name] = dict(image=IMAGES["redis"], volumes=["./bin:/app:ro", "./config:/cfg:ro"],
                              entrypoint=[f"/app/{name}", "--config", f"/cfg/{name}.yaml"])
    services["test"] = dict(image=IMAGES["redis"], volumes=["./bin:/app:ro", "./config/sync.yaml:/cfg/sync.yaml:ro", "./config/server.yaml:/cfg/server.yaml:ro"],
                            entrypoint=["sleep", "infinity"], environment={
        "KERYNEX_TEST_REDIS": "redis:6379",
        "KERYNEX_TEST_ADMIN": "/app/admin",
        "KERYNEX_STORAGE_TEST_CONFIG": "/cfg/sync.yaml",
        "KERYNEX_REACTION_TEST_POSTGRES": f"postgres://kerynex:{pg}@postgres/kerynex?sslmode=disable",
        "KERYNEX_SERVER": "http://server:8080", "KERYNEX_GATEWAY": "ws://gateway:8444",
        "KERYNEX_E2E_VERIFY_CODE": code, "KERYNEX_E2E_CODEC": codec,
    })
    config = {"services": services, "networks": {"default": {"internal": True}}}
    (work / "compose.yaml").write_text(json.dumps(config))
    return [s for s in services if s not in PROGRAMS]


def report(result, required, allowed_skips=()):
    # Test output may include temporary tokens. Emit only top-level test names.
    outcomes = re.findall(r"^--- (PASS|FAIL|SKIP): (Test\w+) ", result.stdout, re.M)
    passed = {name for state, name in outcomes if state == "PASS"}
    skipped = {name for state, name in outcomes if state == "SKIP"}
    for state, name in outcomes:
        print(state, name)
    print(f"{len(passed)} passed, {len(skipped)} skipped", flush=True)
    if result.returncode:
        # Only report local test locations, never raw assertion output or paths.
        files = {p.name for p in (ROOT / "e2etest").glob("*.go")}
        for name, line in sorted(set(re.findall(r"\b(\w+\.go):(\d{1,6})\b", result.stdout))):
            if name in files:
                print(f"Test location {name}:{line}")
    if result.returncode or not set(required) <= passed or skipped - set(allowed_skips):
        raise RuntimeError("Test process failed or a required test did not run")


def run(work, message, update, codec):
    build(work)
    infrastructure = configure(work, message, update, codec)
    project = "kerynex-test-" + secrets.token_hex(6)

    def compose(*args, data=None, check=True, timeout=420):
        cmd = ["docker", "compose", "-p", project, "-f", "compose.yaml", *args]
        result = subprocess.run(cmd, cwd=work, input=data, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=timeout)
        if check and result.returncode:
            raise RuntimeError(f"Compose step failed: {args[0]} {args[-1][:60]}")
        return result

    def execute(*args, **options):
        return compose("exec", "-T", *args, **options)

    def wait(*args):
        for _ in range(75):
            if not execute(*args, check=False, timeout=20).returncode:
                return
            time.sleep(2)
        raise RuntimeError("Service not ready: " + args[-1])

    try:
        print(f"Starting {project}, message={message}, update={update}", flush=True)
        compose("up", "-d", *infrastructure)
        wait("postgres", "pg_isready", "-U", "kerynex", "-h", "127.0.0.1")
        wait("redis", "redis-cli", "ping")
        wait("test", "wget", "-qO-", "http://minio:9000/health")
        if "scylladb" in infrastructure:
            wait("scylladb", "cqlsh", "-e", "SHOW VERSION")
            execute("scylladb", "cqlsh", data=(ROOT / "db/scylla/init.cql").read_text())
            for migration in sorted((ROOT / "db/scylla/migrations").glob("*.up.cql")):
                execute("scylladb", "cqlsh", "-k", "kerynex", data=migration.read_text())
        for pkg, tests in DB_TESTS.items():
            match = "^(" + "|".join(tests) + ")$"
            directory = "/app/db/postgres" if pkg == "postgres" else "/app/internal/domain/" + pkg
            result = execute("-w", directory, "test", "/app/" + pkg + ".test",
                             "-test.v", "-test.run", match, check=False)
            report(result, tests)
        compose("run", "--rm", "--no-deps", "server", "--migrate-postgres")
        result = execute("test", "/app/storage", "-test.v", "-test.timeout=2m", check=False)
        report(result, ["TestStorageContract", "TestThreadIndex", "TestThreadWidePage", "TestConcurrentWriters"])
        compose("up", "-d", "server", "sync", "worker", "gateway")
        for name, port in (("server", 8080), ("sync", 8080), ("worker", 8080), ("gateway", 8444)):
            wait("test", "wget", "-qO-", f"http://{name}:{port}/healthz")
        init = execute("test", "/app/admin", "init-agentroot", "--grpc-addr", "server:9090")
        values = dict(line.split(": ", 1) for line in init.stdout.splitlines() if ": " in line)
        with (work / "config/agentroot.yaml").open("a") as config:
            config.write("\ntoken: " + json.dumps(values["Token"]) + "\nsecret_key: " + json.dumps(values["Secret Key"]) + "\n")
        compose("up", "-d", "agentroot")
        time.sleep(2)
        result = execute("test", "/app/e2e", "-test.v", "-test.timeout=12m", timeout=780, check=False)
        counts = re.findall(r"^RPC (/api\.v1\.\w+/\w+) (\d+)$", result.stdout, re.M)
        for path, calls in counts:
            print(f"RPC {codec} {path} {calls}")
        report(result, ["TestChatWorkflows", "TestActivity", "TestGroupActivity", "TestTaskApproval", "TestWebErasure", "TestPrivateAppeal", "TestSafetyFiles", "TestAgentAttachmentScope", "TestSafety", "TestThreadHistory", "TestThreadReadPosition", "TestAgent_SelfConfiguration", "TestMessageContentPolicy", "TestGroupSenderDedup", "TestGroupFormerMember", "TestConcurrentGroupExit", "TestGroupLeaveDuringStream", "TestMedia_PrivateAccess"], SKIPS)
        if not counts or any(calls == "0" for _, calls in counts):
            raise RuntimeError("A public RPC has no decoded response")
    finally:
        compose("down", "--volumes", "--remove-orphans")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--codec", choices=("proto", "json"), default="proto")
    for arg in ("--message", "--update"):
        parser.add_argument(arg, choices=("postgres", "scylla"), default="postgres")
    options = parser.parse_args()
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(1))
    with tempfile.TemporaryDirectory(prefix="kerynex-test-") as staging:
        run(Path(staging), options.message, options.update, options.codec)
