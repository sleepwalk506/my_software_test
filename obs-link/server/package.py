# SPDX-License-Identifier: GPL-2.0-or-later
"""Build separate public client and server packages with no credentials."""
import io
import os
from pathlib import Path
from subprocess import check_output
import tarfile
from zipfile import ZIP_DEFLATED, ZipFile

root = Path(__file__).resolve().parents[1]
build = root / "build"
os.chdir(root)
sources = [
    Path(p) for p in (
        ".gitignore", "obs-link.c", "room-bridge.h", "LICENSE", "README.md",
        "setup.nsi", "build-room.sh", "build-windows.sh", "rtc/go.mod", "rtc/go.sum",
        "tests/peer.c", "tests/run.sh", "tests/rooms.sh", "tests/bundle.sh",
        "server/DEPLOY.md", "server/install.sh", "server/obs-link.service", "server/package.py"
    )
] + sorted(Path("rtc").rglob("*.go"))
licenses = {
    "GPL-2.txt": Path("LICENSE"),
    "MinGW-w64.txt": Path(os.getenv("MINGW_LICENSE", "/usr/share/doc/mingw-w64-x86-64-dev/copyright")),
    "Go.txt": Path(check_output(["go", "env", "GOROOT"], text=True).strip()) / "LICENSE",
}
for line in check_output(
    ["go", "list", "-m", "-f", "{{if and .Dir .Version}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}", "all"],
    cwd="rtc", text=True
).splitlines():
    module, folder = line.split(" ", 1)
    notices = [f for f in Path(folder).iterdir() if f.name in ("LICENSE", "LICENSE.txt", "NOTICE")]
    assert notices, module
    for f in notices:
        licenses[module + "/" + f.name] = f


def add_sources(z):
    for path in sources:
        z.write(path, "obs-link/" + str(path))


def add_notices(z):
    for name, path in licenses.items():
        z.write(path, "licenses/" + name)


with ZipFile(build / "licenses.zip", "w", ZIP_DEFLATED) as z:
    add_notices(z)
with ZipFile(build / "obs-link-universal-source.zip", "w", ZIP_DEFLATED) as z:
    add_sources(z)
with ZipFile(build / "obs-link-universal-windows-x64.zip", "w", ZIP_DEFLATED) as z:
    for filename in ("obs-link.dll", "obs-link-rtc.exe"):
        rel = Path("obs-link/bin/64bit") / filename
        z.write(build / "windows" / rel, str(rel))
    z.writestr("obs-link/data/", b"", compress_type=0)
    z.write("server/DEPLOY.md", "server/DEPLOY.md")
    z.write("README.md", "README.md")
    z.write(build / "obs-link-universal-source.zip", "source.zip")
    add_notices(z)
payload = io.BytesIO()
with tarfile.open(fileobj=payload, mode="w:gz") as tar:
    for entry in (build / "linux/obs-roomd",
                  Path("server/obs-link.service"), Path("server/install.sh")):
        info = tar.gettarinfo(str(entry), entry.name)
        info.uid = info.gid = 0
        info.uname = info.gname = "root"
        info.mode = 0o755 if entry.name in ("install.sh", "obs-roomd") else 0o644
        with entry.open("rb") as f:
            tar.addfile(info, f)
with ZipFile(build / "obs-link-v2-server-linux-x64.zip", "w", ZIP_DEFLATED) as z:
    z.writestr("server.tar.gz", payload.getvalue())
    z.write("server/DEPLOY.md", "DEPLOY.md")
    z.write(build / "obs-link-universal-source.zip", "source.zip")
    add_notices(z)
