#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d "$PWD/build/bundle-test-XXXXXX")
trap 'rm -rf "$work"' EXIT
"${SEVENZIP:-7z}" x -y "-o$work/setup" build/OBS-Link-IPv6-Setup-x64.exe >/dev/null
python3 - "$work/setup" <<'PY'
import json
import subprocess
import sys
from pathlib import Path
from zipfile import ZipFile
setup = Path(sys.argv[1])
base = Path("build")
with ZipFile(base / "obs-link-ipv6-windows-x64.zip") as archive:
    paths = [
        "obs-link-ipv6/bin/64bit/obs-link-ipv6.dll",
        "obs-link-ipv6/bin/64bit/obs-link-peer6.exe",
        "obs-link-ipv6/README.md", "obs-link-ipv6/source.zip", "obs-link-ipv6/licenses.zip",
    ]
    assert sorted(archive.namelist()) == sorted(paths + ["obs-link-ipv6/data/"])
    for path in paths:
        content = archive.read(path)
        installed, = setup.rglob(Path(path).name)
        assert installed.read_bytes() == content, path
        if path.endswith((".exe", ".dll")):
            assert content[:2] == b"MZ"
            assert (base / "windows" / path).read_bytes() == content
            for forbidden in (b"obs-link-iroh", b"relay.n0.iroh.link", b"obs-link-rtc", b"OBS_LINK_SHORT_TTL"):
                assert forbidden not in content
    assert b"obs_link_room_ipv6" in archive.read(paths[0])
    # Use Go build metadata. The compiler may inline string literals.
    metadata = json.loads(subprocess.check_output([
        "go", "version", "-m", "-json", base / "windows" / paths[1]
    ]))
    settings = {item["Key"]: item["Value"] for item in metadata["Settings"]}
    assert settings["GOOS"] == "windows" and settings["GOARCH"] == "amd64"
    assert "localtest" not in settings.get("-tags", "")
    assert metadata["Path"].endswith("/obs-link-ipv6/peer")
    deps = {item["Path"] for item in metadata["Deps"]}
    assert "github.com/pion/dtls/v3" in deps
    assert not any(word in dep for dep in deps for word in ("turn/", "stun/", "webrtc/"))
with ZipFile(base / "obs-link-ipv6-source.zip") as sources:
    for path in sources.namelist():
        rel = Path(path).relative_to("obs-link-ipv6")
        assert rel.parts[0] != "build" and rel.read_bytes() == sources.read(path)
with ZipFile(base / "licenses.zip") as licenses:
    assert licenses.testzip() is None
    assert any("pion/dtls/" in name for name in licenses.namelist())
print("Windows installer, portable archive, release build, source and licenses OK")
PY
