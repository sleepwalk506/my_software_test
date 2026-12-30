#!/usr/bin/env bash
# Sourced by run.sh. Only the test build permits loopback room addresses.
set -euo pipefail
umask 077
(
    cd rtc
    go build -o ../build/obs-roomd ./cmd/roomd
    go build -ldflags='-X main.localTest=on' -o ../build/obs-link-rtc ./cmd/peer
)
work=$(mktemp -d "$PWD/build/room-test-XXXXXX")
trap 'if [[ -n ${server:-} ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi; rm -rf "$work"' EXIT
build/obs-roomd -ip 127.0.0.1 -dir "$work/state" init
build/obs-roomd -dir "$work/state" -bind 127.0.0.1 serve >build/room-server.log 2>&1 &
server=$!
# Keep credentials and both test modules isolated from any installed plugin.
cp build/obs-link.so build/obs-link-rtc "$work/"
export LINK_CODE_FILE
run_peer reject 0
run_peer unbound 0
for mode in room-direct room-relay; do
    LINK_CODE_FILE="$work/$mode.code"
    if [[ "$mode" == room-direct ]]; then
        export OBS_LINK_RELAY_ONLY=0
        LINK_BIND_FILE="$work/state/host.key" run_peer "$mode" 0 & first=$!
    else
        # Fresh helper, same Windows-equivalent host profile, no new binding.
        export OBS_LINK_RELAY_ONLY=1
        run_peer "$mode" 0 & first=$!
    fi
    for i in {1..120}; do
        [[ ! -s "$LINK_CODE_FILE" ]] || break
        sleep 0.05
    done
    rc=0
    run_peer "$mode" 1 || rc=1
    wait "$first" || rc=1
    [[ "$rc" == 0 ]] || exit 1
    path=直连
    if [[ "$mode" == room-relay ]]; then path=中转; fi
    for side in 0 1; do
        log="build/$mode-$side.log"
        grep -q "双方已连接 · $path" "$log"
        if grep -qF "$(cat "$LINK_CODE_FILE")" "$log"; then exit 1; fi
    done
done
test -s "$work/profile-0/OBS-Link/host-v2.dat"
test ! -e "$work/profile-1/OBS-Link"
run_peer reload 0
