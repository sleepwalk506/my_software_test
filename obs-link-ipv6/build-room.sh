#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")"
bash build-windows.sh
(
    cd peer
    go mod verify
    export CGO_ENABLED=0 GOOS=windows GOARCH=amd64
    go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w" \
        -o ../build/windows/obs-link-ipv6/bin/64bit/obs-link-peer6.exe .
)
python3 package.py
makensis -V2 -INPUTCHARSET UTF8 setup.nsi
