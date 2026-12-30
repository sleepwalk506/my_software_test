# SPDX-License-Identifier: GPL-2.0-or-later
"""Build the two ZIP files and shared notices from a fixed file list."""
import os
from pathlib import Path
from subprocess import check_output
from zipfile import ZIP_DEFLATED, ZipFile

os.chdir(Path(__file__).resolve().parent)
build = Path("build")
sources = [
    ".gitignore", "obs-link.c", "room-bridge.h", "LICENSE", "README.md", "setup.nsi",
    "build-room.sh", "build-windows.sh", "package.py", "peer/go.mod", "peer/go.sum",
    "peer/address_other.go", "peer/address_windows.go", "peer/fixture.go", "peer/production.go",
    "peer/main.go", "peer/room.go", "peer/media.go", "peer/room_test.go",
    "tests/peer.c", "tests/run.sh", "tests/rooms.sh", "tests/protocol.sh",
    "tests/protocol.py", "tests/bundle.sh",
]
notices = {
    "GPL-2.txt": Path("LICENSE"),
    "MinGW-w64.txt": Path(os.getenv("MINGW_LICENSE", "/usr/share/doc/mingw-w64-x86-64-dev/copyright")),
    "Go.txt": Path(check_output(["go", "env", "GOROOT"], text=True).strip()) / "LICENSE",
}
deps = check_output([
    "go", "list", "-mod=readonly", "-deps", "-f",
    "{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}", ".",
], cwd="peer", env={**os.environ, "GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "0"}, text=True)
for dep in sorted(set(deps.splitlines()) - {""}):
    module, directory = dep.split(" ", 1)
    folder = Path(directory)
    notices[module + "/LICENSE"] = folder / "LICENSE"
    for path in (folder / "LICENSES").glob("*.txt"):
        notices[module + "/LICENSES/" + path.name] = path
    for name in ("NOTICE", "PATENTS"):
        if (folder / name).is_file():
            notices[module + "/" + name] = folder / name

with ZipFile(build / "licenses.zip", "w", ZIP_DEFLATED, strict_timestamps=False) as z:
    for name, path in sorted(notices.items()):
        z.write(path, name)
with ZipFile(build / "obs-link-ipv6-source.zip", "w", ZIP_DEFLATED) as z:
    for name in sources:
        z.write(name, "obs-link-ipv6/" + name)
with ZipFile(build / "obs-link-ipv6-windows-x64.zip", "w", ZIP_DEFLATED) as z:
    for filename in ("obs-link-ipv6.dll", "obs-link-peer6.exe"):
        rel = Path("obs-link-ipv6/bin/64bit") / filename
        z.write(build / "windows" / rel, str(rel))
    z.writestr("obs-link-ipv6/data/", b"", compress_type=0)
    z.write("README.md", "obs-link-ipv6/README.md")
    z.write(build / "obs-link-ipv6-source.zip", "obs-link-ipv6/source.zip")
    z.write(build / "licenses.zip", "obs-link-ipv6/licenses.zip")
