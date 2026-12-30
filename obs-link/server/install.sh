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
state=/var/lib/obs-link
server=/usr/local/bin/obs-roomd
user_id=${SUDO_UID:-0}
group_id=${SUDO_GID:-0}
test -s obs-roomd && test -s obs-link.service && test -s windows-template.zip
if [[ ! -e "$state" ]]; then
    ./obs-roomd -ip "$ip" -dir "$state" init
fi
# Do not replace an existing identity when updating or after an IP typo.
./obs-roomd -ip "$ip" -dir "$state" -out "$state/invite.zip" bundle
install -m 0755 obs-roomd "$server"
install -m 0644 obs-link.service /etc/systemd/system/obs-link.service
systemctl daemon-reload
systemctl enable obs-link.service
systemctl restart obs-link.service
curl --noproxy '*' --cacert "$state/server.crt" --connect-to "$ip:8443:127.0.0.1:8443" \
    --fail --silent --show-error --retry 5 --retry-connrefused --retry-delay 1 \
    --max-time 4 "https://$ip:8443/healthz" | grep -qx ok
systemctl is-active --quiet obs-link.service
# Move atomically, never chmod an arbitrary pre-existing destination.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
install -o "$user_id" -g "$group_id" -m 0600 "$state/invite.zip" "$tmp/obs-link-invite.zip"
mv -fT "$tmp/obs-link-invite.zip" "$PWD/obs-link-invite.zip"
echo 'OK. Download obs-link-invite.zip and share it privately with your co-host.'
