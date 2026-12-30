# SPDX-License-Identifier: GPL-2.0-or-later
"""Pack only explicitly selected project files and published license notices."""
import json
import os
from pathlib import Path
from subprocess import check_output
from zipfile import ZIP_DEFLATED, ZipFile

root = Path(__file__).resolve().parent
os.chdir(root)
build = root / "build"
sources = [
    ".gitignore", "obs-link.c", "room-bridge.h", "LICENSE", "README.md",
    "setup.nsi", "build-room.sh", "build-windows.sh", "package.py",
    "iroh/Cargo.toml", "iroh/Cargo.lock", "iroh/src/main.rs",
    "iroh/src/media.rs", "iroh/src/room.rs", "tests/peer.c", "tests/run.sh",
    "tests/rooms.sh", "tests/bundle.sh", "tests/check.py",
]
rust = Path(check_output(["rustc", "--print", "sysroot"], text=True).strip()) / "share/doc/rust"
notices = {
    "GPL-2.txt": Path("LICENSE"),
    "MinGW-w64.txt": Path(os.getenv("MINGW_LICENSE", "/usr/share/doc/mingw-w64-x86-64-dev/copyright")),
    "rust/COPYRIGHT-library.html": rust / "COPYRIGHT-library.html",
}
for f in (rust / "licenses").iterdir():
    if f.is_file():
        notices["rust/" + f.name] = f

metadata = json.loads(check_output([
    "cargo", "metadata", "--manifest-path", "iroh/Cargo.toml", "--locked",
    "--format-version", "1", "--filter-platform", "x86_64-pc-windows-gnu",
]))
inventory = []
for package in metadata["packages"]:
    if not package["source"]:
        continue
    label = package["name"] + "-" + package["version"]
    folder = Path(package["manifest_path"]).parent
    inventory.append(f"{label}\t{package['license']}\t{package['repository']}")
    files = [f for f in folder.iterdir() if f.is_file() and
             f.name.upper().startswith(("LICENSE", "LICENCE", "COPYING", "NOTICE", "COPYRIGHT"))]
    if not files:
        # Some dual-licensed crates ship no license files in the registry.
        assert "Apache-2.0" in package["license"], label
        files = [rust / "licenses" / "Apache-2.0.txt"]
    for f in files:
        notices[f"crates/{label}/{f.name}"] = f

with ZipFile(build / "licenses.zip", "w", ZIP_DEFLATED, strict_timestamps=False) as z:
    z.writestr("crates.txt", "\n".join(sorted(inventory)) + "\n")
    for name, path in sorted(notices.items()):
        z.write(path, name)
with ZipFile(build / "obs-link-iroh-source.zip", "w", ZIP_DEFLATED) as z:
    for name in sources:
        z.write(name, "obs-link-iroh/" + name)
with ZipFile(build / "obs-link-iroh-windows-x64.zip", "w", ZIP_DEFLATED) as z:
    for filename in ("obs-link.dll", "obs-link-iroh.exe"):
        rel = Path("obs-link/bin/64bit") / filename
        z.write(build / "windows" / rel, str(rel))
    z.writestr("obs-link/data/", b"", compress_type=0)
    z.write("README.md", "obs-link/README.md")
    z.write(build / "obs-link-iroh-source.zip", "obs-link/source.zip")
    z.write(build / "licenses.zip", "obs-link/licenses.zip")
