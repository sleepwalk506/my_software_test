#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")"
bash build-windows.sh
target=${CARGO_TARGET_DIR:-$PWD/build/cargo}
triple=x86_64-pc-windows-gnu
(
    unset CFLAGS LDLIBS
    export CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER="${CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER:-x86_64-w64-mingw32-gcc-posix}"
    export CC_x86_64_pc_windows_gnu="${CC_x86_64_pc_windows_gnu:-$CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER}"
    cargo build --manifest-path iroh/Cargo.toml --locked --release --target "$triple" --target-dir "$target"
)
cp "$target/$triple/release/obs-link-iroh.exe" build/windows/obs-link/bin/64bit/
python3 package.py
makensis -V2 -INPUTCHARSET UTF8 setup.nsi
