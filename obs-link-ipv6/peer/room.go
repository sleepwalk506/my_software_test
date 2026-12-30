// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"hash/crc32"
	"net/netip"
	"strings"
	"time"
)

const (
	roomVersion = 0x61
	roomPort    = 47831
	roomTTL     = 5 * time.Minute
	codeLen     = 56
)

var alphabet = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// One numeric endpoint, no names or URLs. The port is fixed by this version.
// The room code is a secret, never a process argument or a logging field.
type room struct {
	ip     netip.Addr
	secret [16]byte
}

func newRoom(ip netip.Addr) room {
	r := room{ip: ip}
	rand.Read(r.secret[:])
	return r
}

func (r room) code() string {
	var b [35]byte
	b[0] = roomVersion
	addr := r.ip.As16()
	copy(b[1:17], addr[:])
	copy(b[17:33], r.secret[:])
	binary.BigEndian.PutUint16(b[33:], uint16(crc32.ChecksumIEEE(b[:33])))
	return alphabet.EncodeToString(b[:])
}

func parseRoom(code string) (room, bool) {
	if len(code) > 128 {
		return room{}, false
	}
	code = strings.NewReplacer(" ", "", "-", "", "\t", "", "\r", "", "\n", "").Replace(code)
	if len(code) != codeLen {
		return room{}, false
	}
	b, err := alphabet.DecodeString(strings.ToUpper(code))
	if err != nil || len(b) != 35 || b[0] != roomVersion ||
		binary.BigEndian.Uint16(b[33:]) != uint16(crc32.ChecksumIEEE(b[:33])) {
		return room{}, false
	}
	ip := netip.AddrFrom16([16]byte(b[1:17]))
	if !allowed(ip) {
		return room{}, false
	}
	return room{ip, [16]byte(b[17:33])}, true
}

// Accept native global unicast addresses only. Exclude special-purpose,
// documentation and legacy transition ranges, including Teredo and 6to4.
var global = netip.MustParsePrefix("2000::/3")
var reserved = []netip.Prefix{
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicV6(ip netip.Addr) bool {
	if !global.Contains(ip) || ip.Zone() != "" {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
