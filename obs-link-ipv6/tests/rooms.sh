#!/usr/bin/env bash
# Sourced by run.sh. Only the integration binary accepts ::1 room codes.
set -euo pipefail
umask 077
work=$(mktemp -d "$PWD/build/room-test-XXXXXX")
trap 'rm -rf "$work"' EXIT
cp build/obs-link.so "$work/"
( cd peer; CGO_ENABLED=0 go build -tags localtest -o "$work/obs-link-peer6" . )
export LINK_CODE_FILE="$work/room.code"
run_peer reject 0
run_peer invalid 0
run_peer room-direct 0 & first=$!
for i in {1..160}; do
    [[ ! -s "$LINK_CODE_FILE" ]] || break
    sleep 0.05
done
rc=0
run_peer room-direct 1 || rc=1
wait "$first" || rc=1
[[ "$rc" == 0 ]] || exit 1
for side in 0 1; do
    log="build/room-direct-$side.log"
    grep -q '双方已连接 · IPv6 直连' "$log"
    if grep -qF "$(tr -d '[:space:]' <"$LINK_CODE_FILE")" "$log"; then exit 1; fi
done
run_peer reload 0
