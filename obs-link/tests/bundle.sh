#!/usr/bin/env bash
# Verify the release archive, private provisioning, TLS and the bundled daemon
# without installing system files or exposing a network listener.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d "$PWD/build/bundle-test-XXXXXX")
trap 'if [[ -n ${server:-} ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi; rm -rf "$work"' EXIT
unzip -q build/obs-link-room-server-linux-x64.zip -d "$work"
(cd rtc && go build -o "$work/obs-link-rtc" ./cmd/peer)
cd "$work"
tar -xzf server.tar.gz
bash -n install.sh
test -x obs-roomd
if command -v systemd-analyze >/dev/null && [[ -w /run/systemd || -w /run ]]; then
    mkdir -p root/usr/local/bin root/etc/systemd/system
    cp obs-roomd root/usr/local/bin/
    cp obs-link.service root/etc/systemd/system/
    for unit in sysinit.target basic.target shutdown.target network-online.target sockets.target; do
        printf '[Unit]\nDefaultDependencies=no\n' >"root/etc/systemd/system/$unit"
    done
    systemd-analyze --root="$work/root" verify obs-link.service
fi
./obs-roomd -ip 127.0.0.1 init
./obs-roomd -ip 127.0.0.1 bundle
if ./obs-roomd -ip 127.0.0.2 bundle 2>/dev/null; then exit 1; fi
./obs-roomd -bind 127.0.0.1 serve >server.log 2>&1 &
server=$!
sleep .3
curl --noproxy '*' --cacert state/server.crt -fsS https://127.0.0.1:8443/healthz | grep -qx ok
python3 - <<'PY'
import json, os, signal, socket, subprocess, time
from pathlib import Path
from zipfile import ZipFile
with ZipFile('obs-link-invite.zip') as z:
    assert z.testzip() is None
    base='obs-link/bin/64bit/'
    for binary in ['obs-link.dll','obs-link-rtc.exe']:
        assert z.read(base+binary).startswith(b'MZ')
    raw=z.read(base+'room.json')
    assert raw==Path('state/room.json').read_bytes()
    assert set(json.loads(raw))=={'IP','Certificate','Token'}
    assert not any('server.key' in name for name in z.namelist())
    assert not any(b'BEGIN EC PRIVATE KEY' in z.read(name) for name in z.namelist())
    Path('room.json').write_bytes(raw)
assert os.stat('obs-link-invite.zip').st_mode & 0o077 == 0
def start(command):
    p=subprocess.Popen(['./obs-link-rtc'],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
    p.stdin.write(command+'\n')
    p.stdin.flush()
    return p
def ready(p):
    while True:
        line=p.stdout.readline().strip()
        if line.startswith('READY '):
            _,tx,rx,path=line.split()
            assert path=='DIRECT'
            return int(tx),int(rx)
        assert line in ('MATCH','UP'),line
signal.alarm(40)
a=start('CREATE')
code=a.stdout.readline().strip()
assert code.startswith('CODE ')
b=start('JOIN '+code.split()[1])
try:
    tx1,rx1=ready(a)
    tx2,rx2=ready(b)
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as r:
        r.bind(('127.0.0.1',rx2))
        r.settimeout(3)
        msg=(b'G'+b'A'*187)*6
        def check():
            r.sendto(msg,('127.0.0.1',tx1))
            assert r.recv(2048)==msg
        check()
        # Pause this test child long enough to miss ICE keepalives.
        b.send_signal(signal.SIGSTOP)
        try:
            assert a.stdout.readline().strip()=='DOWN'
        finally:
            b.send_signal(signal.SIGCONT)
        assert a.stdout.readline().strip()=='UP'
        check()
        time.sleep(10)  # Keep the room across at least one WSS heartbeat.
        check()
    a.stdin.close()
    assert a.wait(4)==0 and b.wait(4)==0
finally:
    for p in (a,b):
        if p.poll() is None:
            p.kill()
            p.wait()
print('Release, pinned TLS, temporary peer interruption, heartbeat and hangup OK')
PY
