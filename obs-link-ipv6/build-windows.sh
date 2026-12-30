#!/usr/bin/env bash
# Cross-compile against installed libobs headers and an official Windows obs.dll.
set -euo pipefail
cd "$(dirname "$0")"
: "${OBS_DLL:?Set OBS_DLL to the absolute path of bin/64bit/obs.dll}"
: "${OBS_INCLUDE:=/usr/include/obs}"
: "${CROSS:=x86_64-w64-mingw32-}"
: "${CC_WIN:=${CROSS}gcc-posix}"
out=build/windows/obs-link-ipv6/bin/64bit
mkdir -p "$out"
"${CROSS}objdump" -p "$OBS_DLL" > build/exports.txt
{
    echo 'LIBRARY obs.dll'
    echo 'EXPORTS'
    awk '/^\[Ordinal\/Name Pointer\]/{x=1;next} x && $1~/^\[/ && $NF ~ /^[a-zA-Z_][a-zA-Z_0-9]*$/ {print $NF}' build/exports.txt
} > build/obs.def
"${CROSS}dlltool" -d build/obs.def -l build/libobs.a
"$CC_WIN" -std=gnu11 -O2 -Wall -Wextra -Werror -I"$OBS_INCLUDE" -shared -static -s \
    -Wl,--no-insert-timestamp obs-link.c -Lbuild -lobs -lpthread -o "$out/obs-link-ipv6.dll"
"${CROSS}objdump" -p "$out/obs-link-ipv6.dll" > build/imports.txt
grep -E 'DLL Name:|obs_module_(load|set_pointer|ver)$' build/imports.txt
