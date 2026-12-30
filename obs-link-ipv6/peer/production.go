//go:build !localtest

// SPDX-License-Identifier: GPL-2.0-or-later
package main

import "net/netip"

func allowed(ip netip.Addr) bool { return publicV6(ip) }
func hostAddress() netip.Addr    { return localAddress() }

const waitForGuest = roomTTL
