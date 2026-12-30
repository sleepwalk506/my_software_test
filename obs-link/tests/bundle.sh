#!/usr/bin/env bash
# Verify the release archive, private provisioning, TLS and the bundled daemon
# without installing system files or exposing a network listener.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d "$PWD/build/bundle-test-XXXXXX")
trap 'if [[ -n ${server:-} ]]; then kill "$server" 2>/dev/null || true; wait "$server" || true; fi; rm -rf "$work"' EXIT
unzip -q build/obs-link-v2-server-linux-x64.zip -d "$work"
(cd rtc && go build -ldflags='-X main.localTest=on' -o "$work/obs-link-rtc" ./cmd/peer)
"${SEVENZIP:-7z}" x -y "-o$work/setup" build/OBS-Link-Setup-x64.exe >/dev/null
unzip -tq build/obs-link-universal-windows-x64.zip >/dev/null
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
./obs-roomd -ip 127.0.0.1 check
if ./obs-roomd -ip 127.0.0.2 check 2>/dev/null; then exit 1; fi
./obs-roomd -bind 127.0.0.1 serve >server.log 2>&1 &
server=$!
sleep .3
curl --noproxy '*' --cacert state/server.crt -fsS https://127.0.0.1:8443/healthz | grep -qx ok
python3 - <<'PY'
import os, signal, socket, subprocess, time, tarfile
from pathlib import Path
from zipfile import ZipFile
with tarfile.open('server.tar.gz') as t:
    assert set(t.getnames())=={'obs-roomd','obs-link.service','install.sh'}
with ZipFile('../obs-link-universal-windows-x64.zip') as z:
    assert z.testzip() is None
    for binary in ['obs-link.dll','obs-link-rtc.exe']:
        installed,=Path('setup').rglob(binary)
        data=z.read('obs-link/bin/64bit/'+binary)
        assert data.startswith(b'MZ') and data==installed.read_bytes()
    assert not any(name.endswith(('room.json','host.key','host-v2.dat','server.key','server.crt')) for name in z.namelist())
    assert not any(f.name in ('room.json','host.key','host-v2.dat','server.key','server.crt') for f in Path('setup').rglob('*'))
def start(command,profile='host'):
    env=dict(os.environ,XDG_CONFIG_HOME=str(Path(profile).absolute()))
    p=subprocess.Popen(['./obs-link-rtc'],stdin=subprocess.PIPE,stdout=subprocess.PIPE,env=env,text=True)
    p.stdin.write(command+'\n')
    p.stdin.flush()
    return p
def expect(command,status,profile='host'):
    p=start(command,profile)
    assert p.stdout.readline().strip()=='END '+status
    assert p.wait(3)==0
def ready(p):
    while True:
        line=p.stdout.readline().strip()
        if line.startswith('READY '):
            _,tx,rx,path=line.split()
            assert path=='DIRECT'
            return int(tx),int(rx)
        assert line in ('MATCH','UP'),line
signal.alarm(60)
setup=subprocess.check_output(['./obs-roomd','host-code'],text=True).strip()
assert setup.startswith('OBS2-')
expect('CREATE','unbound')
expect('BIND '+setup,'bound')
bound=Path('host/OBS-Link/host-v2.dat')
assert bound.stat().st_mode & 0o077 == 0
# A different server at the same address must fail before authentication
# and must not replace the previously saved host record.
subprocess.run(['./obs-roomd','-ip','127.0.0.1','-dir','other','init'],check=True)
wrong=subprocess.check_output(['./obs-roomd','-dir','other','host-code'],text=True).strip()
before=bound.read_bytes()
expect('BIND '+wrong,'pin')
assert bound.read_bytes()==before
expect('CREATE','unbound','guest')
expect('JOIN '+setup,'missing','guest')
a=start('CREATE')
code=a.stdout.readline().strip()
assert code.startswith('CODE ')
room=code.split()[1]
assert len(room)==40
expect('BIND '+room,'config','guest')
b=start('JOIN '+room,'guest')
try:
    tx1,rx1=ready(a)
    tx2,rx2=ready(b)
    expect('JOIN '+room,'missing','third')
    assert not Path('guest/OBS-Link').exists()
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
expect('JOIN '+room,'missing','guest')
print('Universal installer, host persistence, guest-only joining, pinning, replay rejection, ICE recovery and hangup OK')
PY
