# SPDX-License-Identifier: GPL-2.0-or-later
"""Drive only the IPv6 loopback test build over private pipes."""
from contextlib import ExitStack
import os
import signal
import socket
import subprocess
import sys
import zlib


def cleanup(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(timeout=3)


def bad_secret(code):
    # Keep the same host and recompute the typo checksum. DTLS must reject it.
    alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    bits = "".join(format(alphabet.index(c), "05b") for c in code)
    data = bytearray(int(bits, 2).to_bytes(35, "big"))
    assert data[1:17] == socket.inet_pton(socket.AF_INET6, "::1")
    data[17] ^= 1
    data[33:] = (zlib.crc32(data[:33]) & 0xffff).to_bytes(2, "big")
    bits = format(int.from_bytes(data, "big"), "0280b")
    return "".join(alphabet[int(bits[i:i+5], 2)] for i in range(0, 280, 5))


def read(proc):
    line = proc.stdout.readline()
    assert line, "Unexpected helper exit"
    return line.strip()


def ready(proc):
    assert read(proc) == "MATCH"
    state, tx, rx = read(proc).split()
    assert state == "READY"
    return int(tx), int(rx)


def exercise(stack):
    def start(command, *, release=False, **env):
        exe = sys.argv[2] if release else sys.argv[1]
        proc = subprocess.Popen([exe], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, text=True, env={**os.environ, **env})
        stack.callback(cleanup, proc)
        proc.stdin.write(command + "\n")
        proc.stdin.flush()
        return proc

    def create(**env):
        proc = start("CREATE", **env)
        state, code = read(proc).split()
        assert state == "CODE" and len(code) == 56
        return proc, code

    def ended(proc, reason):
        assert read(proc) == "END " + reason
        assert proc.wait(timeout=4) == 0
        assert proc.stderr.read() == ""

    ended(start("JOIN invalid"), "missing")
    expiring, old = create(OBS_LINK_SHORT_TTL="1")
    ended(expiring, "expired")
    cancelled, _ = create()
    cancelled.stdin.close()
    ended(cancelled, "ended")
    host, code = create()
    assert code != old
    ended(start("CREATE"), "bind")
    ended(start("JOIN " + code, release=True), "missing")
    print("Expiry, cancellation, occupied port, production rejects loopback OK", flush=True)
    ended(start("JOIN " + bad_secret(code)), "unavailable")
    guest = start("JOIN " + code.lower())
    tx, rx = ready(host)
    tx2, rx2 = ready(guest)
    other = start("JOIN " + code)
    ended(other, "unavailable")
    print("Wrong credential rejected, room still usable, third peer excluded OK", flush=True)

    with socket.socket(socket.AF_INET6, socket.SOCK_DGRAM) as a, \
            socket.socket(socket.AF_INET6, socket.SOCK_DGRAM) as b:
        a.bind(("::1", rx))
        b.bind(("::1", rx2))
        a.settimeout(3)
        b.settimeout(3)

        def check_media():
            for i, (sender, port, receiver) in enumerate(((a, tx, b), (b, tx2, a))):
                media = (b"G" + bytes([i]) * 187) * 6
                sender.sendto(b"invalid", ("::1", port))
                sender.sendto(media, ("::1", port))
                assert receiver.recv(2048) == media

        check_media()
        guest.send_signal(signal.SIGSTOP)
        try:
            assert read(host) == "DOWN"
        finally:
            guest.send_signal(signal.SIGCONT)
        assert read(host) == "UP"
        check_media()
    host.stdin.close()
    for peer in (host, guest):
        assert peer.wait(timeout=4) == 0
        remaining = peer.stdout.read().splitlines()
        assert remaining[-1] == "END ended"
        assert all(e in ("UP", "DOWN") for e in remaining[:-1])
        assert peer.stderr.read() == ""
    print("IPv6 media in both directions, heartbeat recovery, hangup OK")


def deadline(*unused):
    raise TimeoutError("Protocol test timed out")


if __name__ == "__main__":
    signal.signal(signal.SIGALRM, deadline)
    signal.alarm(65)
    with ExitStack() as stack:
        exercise(stack)
