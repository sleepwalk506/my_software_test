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

run_peer() {
    local scenario="$1" side="$2" log="build/$1-$2.log"
    local cfg="$work/profile-$side"
    mkdir -p "$cfg"
    if ! XDG_CONFIG_HOME="$cfg" timeout 25 build/peer "$side" "$work/obs-link.so" "$scenario" > "$log" 2>&1; then
        echo "$scenario $side failed. See $log" >&2
        return 1
    fi
    if grep -qF -f "$work/state/host.key" "$log"; then echo "Host key in logs" >&2; return 1; fi
    echo "$scenario $(grep '^RESULT' "$log")"
}
source tests/rooms.sh
