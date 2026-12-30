#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")"
bash build-windows.sh
(
    cd rtc
    export CGO_ENABLED=0 GOARCH=amd64
    GOOS=windows go build -mod=readonly -trimpath -ldflags="-s -w" \
        -o ../build/windows/obs-link/bin/64bit/obs-link-rtc.exe ./cmd/peer
    GOOS=linux go build -mod=readonly -trimpath -ldflags="-s -w" \
        -o ../build/linux/obs-roomd ./cmd/roomd
)
python3 server/package.py
makensis -V2 -INPUTCHARSET UTF8 setup.nsi
