#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
mkdir -p build
work=$(mktemp -d "$PWD/build/net-test-XXXXXX")
trap 'rm -rf "$work"' EXIT
(
    cd peer
    CGO_ENABLED=0 go build -tags localtest -o "$work/loopback" .
    CGO_ENABLED=0 go build -o "$work/release" .
)
# Do not capture packet contents. Inspect the helper and the driving process.
strace -f -s 0 -o "$work/net.log" -e trace=bind,connect,sendto,sendmsg,sendmmsg \
    python3 tests/protocol.py "$work/loopback" "$work/release"
python3 - "$work/net.log" <<'PY'
import re
import sys
data = open(sys.argv[1]).read()
addresses = re.findall(r'inet_pton\(AF_INET6, "([^"]+)"', data)
assert addresses and set(addresses) == {"::1"}, set(addresses)
assert 'sa_family=AF_INET,' not in data
assert 'sin6_port=htons(47831)' in data
print("Observed IPv6 loopback only, no IPv4 or external destination")
PY
