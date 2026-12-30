#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
# For a dedicated Ubuntu 24.04 x86-64 VPS. Does not modify firewall rules.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
if [[ $# != 1 || "$EUID" != 0 || "$(uname -m)" != x86_64 ]]; then
    echo "Use sudo bash install.sh PUBLIC_IPV4 on an x86-64 Ubuntu VPS." >&2
    exit 1
fi
ip="$1"
if [[ ! "$ip" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ || "$ip" == 127.* ]]; then
    echo 'Use the public IPv4 shown in your cloud console.' >&2
    exit 1
fi
for cmd in curl systemctl install; do command -v "$cmd" >/dev/null; done
test -d /run/systemd/system
state=/var/lib/obs-link-v2
server=/usr/local/bin/obs-roomd
test -x obs-roomd && test -s obs-link.service
if [[ ! -e "$state" ]]; then
    ./obs-roomd -ip "$ip" -dir "$state" init
fi
./obs-roomd -ip "$ip" -dir "$state" check
install -m 0755 obs-roomd "$server"
install -m 0644 obs-link.service /etc/systemd/system/obs-link.service
systemctl daemon-reload
systemctl enable obs-link.service
systemctl restart obs-link.service
curl --noproxy '*' --cacert "$state/server.crt" --connect-to "$ip:8443:127.0.0.1:8443" \
    --fail --silent --show-error --retry 5 --retry-connrefused --retry-delay 1 \
    --max-time 4 "https://$ip:8443/healthz" | grep -qx ok
systemctl is-active --quiet obs-link.service
echo 'OBS Link is ready. Private host binding code below. Do not share it.'
"$server" -dir "$state" host-code
