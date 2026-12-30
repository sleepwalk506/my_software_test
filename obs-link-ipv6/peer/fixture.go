//go:build localtest && !windows

// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net/netip"
	"os"
	"time"
)

// Linux integration tests cannot dial or listen outside IPv6 loopback.
// This file cannot be linked into a Windows build.
func allowed(ip netip.Addr) bool { return ip == netip.IPv6Loopback() }
func hostAddress() netip.Addr    { return netip.IPv6Loopback() }

var waitForGuest = func() time.Duration {
	if os.Getenv("OBS_LINK_SHORT_TTL") == "1" {
		return time.Second
	}
	return roomTTL
}()
