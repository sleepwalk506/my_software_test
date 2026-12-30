// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"encoding/binary"
	"hash/crc32"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPublicAddresses(t *testing.T) {
	for _, s := range []string{"2408:8000::1234", "240e:100::20", "2a02:1::1"} {
		if !publicV6(netip.MustParseAddr(s)) {
			t.Errorf("rejected %s", s)
		}
	}
	for _, s := range []string{"::", "::1", "192.0.2.10", "::ffff:192.0.2.10", "fe80::23", "fd80::50", "ff02::1", "2001::a", "2001:db8::1234", "2002:ab::3", "3fff::1", "64:ff9b::1234"} {
		ip := netip.MustParseAddr(s)
		if publicV6(ip) {
			t.Errorf("accepted %s", s)
		}
		if ip.Is6() && !allowed(ip) {
			if _, ok := parseRoom(newRoom(ip).code()); ok {
				t.Fatalf("parsed restricted address %s", s)
			}
		}
	}
}

func TestRoomCode(t *testing.T) {
	addr := netip.MustParseAddr("240e:120::22")
	if allowed(netip.IPv6Loopback()) {
		addr = netip.IPv6Loopback()
	}
	a := newRoom(addr)
	code := a.code()
	if len(code) != codeLen || code == newRoom(addr).code() {
		t.Fatal("room length or randomness")
	}
	printed := strings.ToLower(code[:7] + " - " + code[7:28] + "\n" + code[28:])
	if b, ok := parseRoom(printed); !ok || b != a {
		t.Fatal("round trip")
	}
	for i, c := range []byte(code) {
		buf := []byte(code)
		buf[i] = '0'
		if c == '0' {
			buf[i] = '1'
		}
		if _, ok := parseRoom(string(buf)); ok {
			t.Fatalf("undetected typo at %d", i)
		}
	}
	buf, _ := alphabet.DecodeString(code)
	buf[0]++
	binary.BigEndian.PutUint16(buf[33:], uint16(crc32.ChecksumIEEE(buf[:33])))
	for _, bad := range []string{"", code[1:], code + "0", strings.Repeat("X", 300), alphabet.EncodeToString(buf)} {
		if _, ok := parseRoom(bad); ok {
			t.Fatal("invalid code accepted")
		}
	}
}

func TestJitter(t *testing.T) {
	now := time.Now()
	j := jitter{pending: make(map[uint64]packet)}
	frame := func(n uint64) packet {
		b := make([]byte, header+tsSize)
		binary.BigEndian.PutUint64(b, n)
		b[header] = 0x47
		b[header+1] = byte(n)
		return packet{b, now}
	}
	j.push(frame(1))
	if j.pop(now) != nil {
		t.Fatal("did not wait for lost packet")
	}
	j.push(frame(0))
	j.push(frame(0))
	if j.pop(now)[1] != 0 || j.pop(now)[1] != 1 {
		t.Fatal("out of order")
	}
	j.push(frame(3))
	if j.pop(now) != nil || j.pop(now.Add(reorder))[1] != 3 {
		t.Fatal("reorder timeout")
	}
	j.push(frame(2))
	j.push(packet{make([]byte, header+tsSize), now})
	if len(j.pending) != 0 {
		t.Fatal("accepted stale or malformed packet")
	}
	for _, n := range []int{0, 1, tsSize - 1, maxMedia + tsSize} {
		if validTS(make([]byte, n)) {
			t.Fatal("invalid media")
		}
	}
}
