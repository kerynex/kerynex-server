#!/usr/bin/env python3
"""Collect notices for the Go executables built by CI and single-host builds."""

import argparse
import base64
import hashlib
import os
from pathlib import Path
import re
import subprocess
import tempfile
import zipfile

SERVER = "github.com/kerynex/kerynex-server"
OWN = {SERVER, "github.com/kerynex/kerynex-proto", "github.com/kerynex/kerynex-x"}
# These commands are built as main modules. Their binaries report (devel),
# so pin the source versions and Go module checksums alongside the build scripts.
TOOLS = {
    "nats-server": ("github.com/nats-io/nats-server/v2", "v2.14.7",
                    "h1:ojHP8O4vIFRJtwZJ1a5ETx+aWpzEjZiu+UCWBEswDWM="),
    "age": ("filippo.io/age", "v1.4.0",
            "h1:1WiolPTPrUqRHJEnqIBkUs31omwmDJTLFwVln7MHorI="),
}
NOTICE = re.compile(r"(?:licen[cs]e|copying|copyright|notice|patents)(?:[_.-].*)?", re.I)


def go(*args):
    return subprocess.check_output(["go", *args], text=True).strip()


def dependencies(binary, version):
    lines = go("version", "-m", str(binary)).splitlines()
    if not lines or not lines[0].endswith(": " + version):
        raise ValueError(f"Go version mismatch for {binary.name}")
    main = TOOLS.get(binary.name)
    path = main[0] if main else SERVER + "/cmd/" + binary.name
    if binary.name == "age":
        path += "/cmd/age"
    if "\tpath\t" + path not in lines:
        raise ValueError(f"Unexpected command for {binary.name}")
    if main:
        yield main
    for line in lines:
        if line.startswith("\t=>\t"):
            raise ValueError("Replace directives are not supported in release binaries")
        if line.startswith("\tdep\t"):
            _, _, module, release, checksum = line.split("\t")
            if module not in OWN:
                yield module, release, checksum


def module_texts(cache, module, version, checksum):
    # The Go module cache escapes uppercase letters with an exclamation mark.
    def escape(value):
        if not re.fullmatch(r"[a-zA-Z0-9_./+~-]+", value) or any(
                part in ("", ".", "..") for part in value.split("/")):
            raise ValueError("Invalid module coordinate")
        return re.sub("[A-Z]", lambda m: "!" + m.group().lower(), value)

    path = cache / "cache/download" / escape(module) / "@v" / (escape(version) + ".zip")
    prefix = f"{module}@{version}/"
    texts = {}
    with zipfile.ZipFile(path) as archive:
        # Go's h1 format hashes the sorted list of per-file checksums and names.
        digest = hashlib.sha256()
        for name in sorted(archive.namelist()):
            if not name.startswith(prefix) or "\n" in name or ".." in Path(name).parts:
                raise ValueError(f"Invalid path in {module}")
            data = archive.read(name)
            digest.update(f"{hashlib.sha256(data).hexdigest()}  {name}\n".encode())
            if not name.endswith("/") and NOTICE.fullmatch(Path(name).name):
                texts[name[len(prefix):]] = data
    if "h1:" + base64.b64encode(digest.digest()).decode() != checksum:
        raise ValueError(f"Module checksum mismatch for {module} {version}")
    if not any("/" not in name for name in texts):
        raise ValueError(f"No top-level notice for {module} {version}")
    return texts


def render(binaries):
    version = go("env", "GOVERSION")
    cache = Path(go("env", "GOMODCACHE"))
    root = Path(go("env", "GOROOT"))
    sections = ["Kerynex server and tools — Go notices"]
    targets = {}
    for binary in sorted(binaries, key=lambda p: p.name):
        if not binary.is_file() or binary.is_symlink():
            raise ValueError(f"Expected a regular executable for {binary.name}")
        for entry in dependencies(binary, version):
            targets.setdefault(entry, set()).add(binary.name)

    def append(label, files):
        sections.append(f"=== {label} ===")
        for name, data in sorted(files.items()):
            if not data.strip() or b"\0" in data:
                raise ValueError(f"Invalid notice for {label}")
            sections.append(name + "\n" + data.decode("utf-8"))

    # Some distributions keep LICENSE one directory above GOROOT.
    license_path = root / "LICENSE"
    if not license_path.is_file():
        license_path = root.parent / "LICENSE"
    runtime = {"LICENSE": license_path.read_bytes()}
    if b"The Go Authors" not in runtime["LICENSE"]:
        raise ValueError("Missing Go license")
    if (root / "PATENTS").is_file():
        runtime["PATENTS"] = (root / "PATENTS").read_bytes()
    vendor = root / "src/vendor"
    for item in vendor.rglob("*"):
        if item.is_file() and NOTICE.fullmatch(item.name):
            runtime[item.relative_to(root).as_posix()] = item.read_bytes()
    if not any(key.startswith("src/vendor/") for key in runtime):
        raise ValueError("Missing Go vendor notices")
    append("Go " + version + " and bundled standard library notices", runtime)
    for entry, commands in sorted(targets.items()):
        module, release, _ = entry
        sections.append("Commands: " + ", ".join(sorted(commands)))
        append(module + " " + release, module_texts(cache, *entry))
    return ("\n\n".join(sections) + "\n").encode("utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("binaries", nargs="+", type=Path)
    args = parser.parse_args()
    text = render(args.binaries)
    with tempfile.NamedTemporaryFile(dir=args.output.parent, delete=False) as out:
        try:
            out.write(text)
            out.close()
            os.chmod(out.name, 0o644)
            os.replace(out.name, args.output)
        finally:
            Path(out.name).unlink(missing_ok=True)
