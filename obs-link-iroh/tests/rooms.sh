#!/usr/bin/env bash
# Sourced by run.sh. Only test builds use the isolated Iroh HTTPS fixture.
set -euo pipefail
umask 077
work=$(mktemp -d "$PWD/build/room-test-XXXXXX")
trap 'if [[ -n ${server:-} ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi; rm -rf "$work"' EXIT
target=${IROH_TEST_TARGET_DIR:-$PWD/build/cargo-test}
( unset CFLAGS LDLIBS; cargo build --manifest-path iroh/Cargo.toml --locked --features local-test --target-dir "$target" )
cp build/obs-link.so "$target/debug/obs-link-iroh" "$work/"
"$work/obs-link-iroh" --test-relay > "$work/server.log" 2>&1 &
server=$!
for i in {1..100}; do
    grep -q '^PORT ' "$work/server.log" && break
    sleep .05
done
OBS_LINK_TEST_PORT=$(awk '/^PORT /{print $2}' "$work/server.log")
[[ "$OBS_LINK_TEST_PORT" =~ ^[0-9]+$ ]]
export OBS_LINK_TEST_PORT LINK_CODE_FILE
run_peer reject 0
run_peer invalid 0
for mode in room-direct room-relay; do
    LINK_CODE_FILE="$work/$mode.code"
    unset OBS_LINK_TEST_RELAY_ONLY
    if [[ "$mode" == room-relay ]]; then export OBS_LINK_TEST_RELAY_ONLY=1; fi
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
        if grep -qF "$(tr -d '[:space:]' <"$LINK_CODE_FILE")" "$log"; then exit 1; fi
    done
done
run_peer reload 0
