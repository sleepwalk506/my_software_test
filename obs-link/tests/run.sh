#!/usr/bin/env bash
# Run from an X11 session, e.g. xvfb-run -a tests/run.sh
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build
export OBS_MODULES="${OBS_MODULES:-/usr/lib/x86_64-linux-gnu/obs-plugins}"
export OBS_RESOURCES="${OBS_RESOURCES:-/usr/share/obs/obs-plugins}"
export OBS_DATA="${OBS_DATA:-/usr/share/obs/libobs/}"
export XDG_CONFIG_HOME="$PWD/build/config"
mkdir -p "$XDG_CONFIG_HOME"
# Debian may link FFmpeg and obs-ffmpeg to two SRT 1.5 variants with
# conflicting process-wide destructors. Use one ABI for this test only.
deps=$(ldd "$OBS_MODULES/obs-ffmpeg.so")
gnutls=$(awk '$1 == "libsrt-gnutls.so.1.5" { print $3 }' <<<"$deps")
if [[ -f "$gnutls" && "$deps" == *"libsrt.so.1.5 =>"* ]]; then
    mkdir -p build/srt
    if [[ ! -e build/srt/libsrt.so.1.5 ]]; then
        ln -s "$gnutls" build/srt/libsrt.so.1.5
    fi
    export LD_LIBRARY_PATH="$PWD/build/srt${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
fi
cc ${CFLAGS:--I/usr/include/obs} -Wall -Wextra -Werror -O2 -g -shared -fPIC obs-link.c -o build/obs-link.so ${LDLIBS:--lobs} -pthread
cc ${CFLAGS:--I/usr/include/obs} -Wall -Wextra -Werror -O2 -g tests/peer.c -o build/peer ${LDLIBS:--lobs -lX11} -lm -pthread

key() { python3 -c 'import secrets;print(secrets.token_hex(16))'; }
run_peer() {
    local scenario="$1" side="$2" log="build/$1-$2.log"
    local cfg="$PWD/build/config/$1-$2"
    mkdir -p "$cfg"
    if ! XDG_CONFIG_HOME="$cfg" timeout 25 build/peer "$side" "${LINK_TEST_MODULE:-$PWD/build/obs-link.so}" "$scenario" > "$log" 2>&1; then
        echo "$scenario $side failed. See $log" >&2
        return 1
    fi
    if grep -Fq "$LINK_TEST_KEY" "$log"; then echo "Session key in logs" >&2; return 1; fi
    echo "$scenario $(grep '^RESULT' "$log")"
}
export LINK_TEST_KEY
LINK_TEST_KEY=$(key)
if [[ "${1:-}" == rooms ]]; then
    source tests/rooms.sh
    exit 0
fi
run_peer reject 0
run_peer alone 0
run_peer reload 0
for mode in normal wrong-key; do
    LINK_TEST_KEY=$(key)
    run_peer "$mode" 0 & first=$!
    if [[ "$mode" == wrong-key ]]; then LINK_TEST_KEY=$(key); fi
    sleep 0.3
    rc=0
    run_peer "$mode" 1 || rc=1
    wait "$first" || rc=1
    [[ "$rc" == 0 ]] || exit 1
done

# Both processes use CLOCK_MONOTONIC. Compare each mic mute to the last
# corresponding tone detected on the other receiver, before speaker playback.
python3 - <<'PY'
import re
from pathlib import Path
t = [tuple(map(int, re.search(r"TIMES mute=(\d+) last_signal=(\d+)",
     Path(f"build/normal-{peer}.log").read_text()).groups())) for peer in range(2)]
for peer in range(2):
    print(f"{peer} -> {1-peer} last tone after mute: {(t[1-peer][1]-t[peer][0])/1e6:.0f} ms")
PY
