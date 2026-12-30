//go:build !windows

// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net"
	"net/netip"
)

func localAddress() netip.Addr {
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err == nil && publicV6(p.Addr()) {
				return p.Addr()
			}
		}
	}
	return netip.Addr{}
}
