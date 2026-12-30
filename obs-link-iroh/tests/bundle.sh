#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
target=${IROH_TEST_TARGET_DIR:-$PWD/build/cargo-test}
work=$(mktemp -d "$PWD/build/bundle-test-XXXXXX")
trap 'rm -rf "$work"' EXIT
( unset CFLAGS LDLIBS; cargo build --manifest-path iroh/Cargo.toml --locked --features local-test --target-dir "$target" )
"${SEVENZIP:-7z}" x -y "-o$work/setup" build/OBS-Link-Iroh-Setup-x64.exe >/dev/null
python3 tests/check.py "$target/debug/obs-link-iroh" "$work/setup"
