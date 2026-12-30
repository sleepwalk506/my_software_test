// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Ask Windows for local adapter data only. Prefer a live default gateway,
// a low interface metric and a stable preferred unicast address.
func localAddress() netip.Addr {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_DNS_SERVER |
		windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_ANYCAST
	var best netip.Addr
	var score uint64
	size := uint32(15 * 1024)
	for tries := 0; tries < 4; tries++ {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET6, flags, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			break
		}
		for a := first; a != nil; a = a.Next {
			if a.OperStatus != windows.IfOperStatusUp || a.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK ||
				a.IfType == windows.IF_TYPE_TUNNEL {
				continue
			}
			rank := uint64(a.Ipv6Metric) << 1
			if a.FirstGatewayAddress == nil {
				rank += 1 << 34
			}
			for u := a.FirstUnicastAddress; u != nil; u = u.Next {
				if u.DadState != windows.IpDadStatePreferred || u.PreferredLifetime == 0 {
					continue
				}
				ip, ok := netip.AddrFromSlice(u.Address.IP())
				if !ok || !publicV6(ip) {
					continue
				}
				cost := rank
				const transient = 2 // IP_ADAPTER_ADDRESS_TRANSIENT
				if u.Flags&transient != 0 {
					cost++
				}
				if !best.IsValid() || cost < score {
					best, score = ip, cost
				}
			}
		}
		break
	}
	return best
}
