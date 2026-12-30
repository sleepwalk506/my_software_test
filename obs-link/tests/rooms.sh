#!/usr/bin/env bash
# Sourced by run.sh in the same OBS/FFmpeg environment as the SRT tests.
set -euo pipefail
umask 077
(
    cd rtc
    go build -o ../build/obs-roomd ./cmd/roomd
    go build -o ../build/obs-link-rtc ./cmd/peer
)
work=$(mktemp -d "$PWD/build/room-test-XXXXXX")
trap 'if [[ -n ${server:-} ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi; rm -rf "$work"' EXIT
build/obs-roomd -ip 127.0.0.1 -dir "$work/state" init
build/obs-roomd -dir "$work/state" -bind 127.0.0.1 serve >build/room-server.log 2>&1 &
server=$!
# Keep credentials and both test modules isolated from any installed plugin.
cp build/obs-link.so build/obs-link-rtc "$work/"
export LINK_CODE_FILE
for mode in room-direct room-relay; do
    export LINK_TEST_MODULE="$work/obs-link.so"
    LINK_CODE_FILE="$work/$mode.code"
    python3 - "$work" "$mode" <<'PY'
from pathlib import Path
import json,sys
work = Path(sys.argv[1])
cfg = json.loads((work/'state/room.json').read_bytes())
cfg['RelayOnly'] = sys.argv[2]=='room-relay'
(work/'room.json').write_text(json.dumps(cfg))
PY
    kill -0 "$server"
    run_peer "$mode" 0 & first=$!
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
