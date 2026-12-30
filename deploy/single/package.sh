#!/usr/bin/env bash
set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
stage=${1:?staging directory}
out=${2:?archive path}
[[ ! -e $out ]] || exit 1
test -s "$stage/site/server.js"
for name in server gateway sync worker admin; do
    [[ $(file "$stage/bin/$name") == *"ELF 64-bit"*"x86-64"* ]]
done
for file in pgsql/bin/{postgres,psql,initdb,pg_isready} redis-server nats-server; do
    test -x "$stage/runtime/$file"
done
(cd "$stage/runtime" && find . -type f ! -name SHA256SUMS -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 >../runtime.sha256)
mv "$stage/runtime.sha256" "$stage/runtime/SHA256SUMS"
files=(runtime.sh install.sh render.sh units.sh check-acme.sh check-nginx.awk nginx.conf.in stop.sh smoke.sh README.md
       storage.sh upgrade-storage.sh rollback-storage.sh rustfs.conf.in rustfs.maps.in monitor.sh snapshot.sh backup.sh STORAGE.md)
for file in "${files[@]}"; do cp "$dir/$file" "$stage/"; done
# Strip local account metadata while preserving executable bits and internal links.
python3 - "$out" "$stage" bin site runtime "${files[@]}" <<'PYTHON'
import gzip
import os
from pathlib import Path
import sys
import tarfile

target = Path(sys.argv[1]).absolute()
stage = Path(sys.argv[2]).resolve()
if stage in target.resolve().parents:
    raise SystemExit("Archive must be outside the staging directory")
os.chdir(stage)

def clean(entry):
    path = Path(entry.name)
    if path.name in (".DS_Store", ".git", ".env") or path.name.startswith((".env.", "._")):
        raise ValueError("Unexpected local metadata in staging directory")
    if entry.issym():
        if Path(entry.linkname).is_absolute() or stage not in path.resolve(strict=True).parents:
            raise ValueError("Invalid staged symlink")
    elif not (entry.isfile() or entry.isdir() or entry.islnk()):
        raise ValueError("Unexpected staged file type")
    entry.uid = entry.gid = entry.mtime = 0
    entry.uname = entry.gname = ""
    entry.pax_headers.clear()
    return entry

with target.open("xb") as dest:
    try:
        with gzip.GzipFile(filename="", fileobj=dest, mode="wb", mtime=0) as stream:
            with tarfile.open(fileobj=stream, mode="w") as archive:
                for item in sys.argv[3:]:
                    archive.add(item, filter=clean)
    except BaseException:
        target.unlink()
        raise
PYTHON
(cd "$(dirname "$out")" && shasum -a 256 "$(basename "$out")" >"$(basename "$out").sha256")
