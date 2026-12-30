# SPDX-License-Identifier: GPL-2.0-or-later
"""Check package parity and exercise the same room protocol on an isolated relay."""
from contextlib import ExitStack
import os
from pathlib import Path
import signal
import socket
import subprocess
import sys
from zipfile import ZipFile
import zlib


def check_setup(setup):
    base = Path("build")
    with ZipFile(base / "obs-link-iroh-windows-x64.zip") as archive:
        expected = [
            "obs-link/bin/64bit/obs-link.dll",
            "obs-link/bin/64bit/obs-link-iroh.exe",
            "obs-link/README.md", "obs-link/source.zip", "obs-link/licenses.zip",
        ]
        assert sorted(archive.namelist()) == sorted(expected + ["obs-link/data/"])
        for path in expected:
            content = archive.read(path)
            installed, = setup.rglob(Path(path).name)
            assert installed.read_bytes() == content, path
            if path.endswith((".exe", ".dll")):
                assert content[:2] == b"MZ"
                assert b"OBS_LINK_TEST_" not in content and b"--test-relay" not in content
                assert (base / "windows" / path).read_bytes() == content
        assert b"aps1-1.relay.n0.iroh.link" in archive.read(expected[1])
    with ZipFile(base / "obs-link-iroh-source.zip") as archive:
        for name in archive.namelist():
            rel = Path(name).relative_to("obs-link-iroh")
            assert rel.parts[0] != "build" and rel.read_bytes() == archive.read(name)
    print("Installer, portable ZIP, source and public relay configuration OK", flush=True)


def read(peer):
    line = peer.stdout.readline()
    assert line, "Unexpected helper exit"
    return line.strip()


def ready(peer):
    assert read(peer) == "MATCH"
    status, tx, rx, route = read(peer).split()
    assert status == "READY" and route in ("RELAY", "DIRECT", "WAIT")
    return int(tx), int(rx)


def next_event(peer):
    while True:
        line = read(peer)
        if not line.startswith("PATH "):
            return line


def mismatched_token(code):
    # Keep the routing fields and checksum valid to exercise admission at the host.
    alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    bits = "".join(format(alphabet.index(c), "05b") for c in code)
    raw = bytearray(int(bits, 2).to_bytes(50, "big"))
    raw[34] ^= 1
    raw[48:] = (zlib.crc32(raw[:48]) & 0xffff).to_bytes(2, "big")
    bits = format(int.from_bytes(raw, "big"), "0400b")
    return "".join(alphabet[int(bits[i:i+5], 2)] for i in range(0, 400, 5))


def cleanup(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(timeout=3)


def exercise(exe, stack):
    def launch(*args, **env):
        proc = subprocess.Popen([exe, *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                text=True, env={**os.environ, **env})
        stack.callback(cleanup, proc)
        return proc

    relay = launch("--test-relay")
    prefix, port = read(relay).split()
    assert prefix == "PORT" and port.isdecimal()

    def start(cmd, **env):
        proc = launch(OBS_LINK_TEST_PORT=port, **env)
        proc.stdin.write(cmd + "\n")
        proc.stdin.flush()
        return proc

    def create(**env):
        proc = start("CREATE", **env)
        prefix, code = read(proc).split()
        assert prefix == "CODE" and len(code) == 80
        return proc, code

    assert read(start("JOIN nonsense")) == "END missing"
    expiring, old_code = create(OBS_LINK_TEST_SHORT_TTL="1")
    assert read(expiring) == "END expired" and expiring.wait(timeout=3) == 0
    cancelled, _ = create()
    cancelled.stdin.close()
    assert read(cancelled) == "END ended" and cancelled.wait(timeout=3) == 0
    host, code = create()
    assert old_code != code
    wrong = start("JOIN " + mismatched_token(code))
    assert read(wrong) == "END unavailable"
    guest = start("JOIN " + code.lower())
    tx, _ = ready(host)
    _, rx = ready(guest)
    other = start("JOIN " + code)
    assert read(other) == "END unavailable"
    print("Invalid, expired, cancelled, wrong credential and occupied rooms OK", flush=True)

    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.bind(("127.0.0.1", rx))
        sock.settimeout(3)
        for value in (0, 1):
            if value:
                guest.send_signal(signal.SIGSTOP)
                try:
                    assert next_event(host) == "DOWN"
                finally:
                    guest.send_signal(signal.SIGCONT)
                assert next_event(host) == "UP"
            payload = (b"G" + bytes([value]) * 187) * 6
            sock.sendto(payload, ("127.0.0.1", tx))
            assert sock.recv(2048) == payload
    host.stdin.close()
    for peer in (host, guest):
        # The suspended peer may have queued notifications on resumption.
        assert peer.wait(timeout=4) == 0
        events = peer.stdout.read().splitlines()
        print("post-interruption", events)
        assert events and events[-1] == "END ended", events
        assert all(e in ("UP", "DOWN") or e.startswith("PATH ") for e in events[:-1])
    print("Media delivery before and after interrupted heartbeat, hangup and exit OK")


def deadline(*unused):
    raise TimeoutError("Test timed out")


if __name__ == "__main__":
    signal.signal(signal.SIGALRM, deadline)
    signal.alarm(75)
    if len(sys.argv) > 2:
        check_setup(Path(sys.argv[2]))
    with ExitStack() as stack:
        exercise(sys.argv[1], stack)
