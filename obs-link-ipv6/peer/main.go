// SPDX-License-Identifier: GPL-2.0-or-later
// OBS owns both pipes. Only fixed protocol events go to stdout.
package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/pion/dtls/v3"
)

func endpoint(ip netip.Addr) *net.UDPAddr {
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, roomPort))
}

// The hint is public protocol metadata. Only the local DTLS implementation
// receives the random credential. Neither side sends it on the wire.
func (r room) options() []dtls.Option {
	return []dtls.Option{
		dtls.WithPSK(func([]byte) ([]byte, error) { return r.secret[:], nil }),
		dtls.WithPSKIdentityHint([]byte("obs-link-v6/1")),
		dtls.WithCipherSuites(dtls.TLS_ECDHE_PSK_WITH_CHACHA20_POLY1305_SHA256),
		dtls.WithExtendedMasterSecret(dtls.RequireExtendedMasterSecret),
		dtls.WithFlightInterval(350 * time.Millisecond),
		dtls.WithMTU(1200),
	}
}

func createRoom(ctx context.Context) (net.Conn, string) {
	ip := hostAddress()
	if !allowed(ip) {
		return nil, "noipv6"
	}
	r := newRoom(ip)
	var opts []dtls.ServerOption
	for _, opt := range r.options() {
		opts = append(opts, opt)
	}
	listener, err := dtls.ListenWithOptions("udp6", endpoint(ip), opts...)
	if err != nil {
		return nil, "bind"
	}
	// Closing the listener after admission keeps only the accepted socket.
	defer listener.Close()
	wait, cancel := context.WithTimeout(ctx, waitForGuest)
	defer cancel()
	stop := context.AfterFunc(wait, func() { listener.Close() })
	defer stop()
	fmt.Println("CODE", r.code())
	for wait.Err() == nil {
		peer, err := listener.Accept()
		if err != nil {
			if wait.Err() != nil {
				break
			}
			return nil, "network"
		}
		remote := peer.RemoteAddr().(*net.UDPAddr).AddrPort().Addr()
		if allowed(remote) {
			handshake, done := context.WithTimeout(wait, 5*time.Second)
			err = peer.(*dtls.Conn).HandshakeContext(handshake)
			done()
			if err == nil && wait.Err() == nil {
				return peer, ""
			}
		}
		// Bad credentials and incomplete handshakes cannot consume the room.
		peer.Close()
	}
	return nil, "expired"
}

func joinRoom(ctx context.Context, code string) (net.Conn, string) {
	r, ok := parseRoom(code)
	if !ok {
		return nil, "missing"
	}
	// Ask the kernel to select the source for this exact peer. UDP connect
	// here performs only a local route lookup, with no discovery packets.
	route, err := net.DialUDP("udp6", nil, endpoint(r.ip))
	if err != nil {
		return nil, "route"
	}
	src := route.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
	route.Close()
	if !allowed(src) {
		return nil, "noipv6"
	}
	socket, err := net.ListenUDP("udp6", &net.UDPAddr{IP: src.AsSlice()})
	if err != nil {
		return nil, "network"
	}
	var opts []dtls.ClientOption
	for _, opt := range r.options() {
		opts = append(opts, opt)
	}
	conn, err := dtls.ClientWithOptions(socket, endpoint(r.ip), opts...)
	if err != nil {
		socket.Close()
		return nil, "network"
	}
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err = conn.HandshakeContext(handshake); err != nil {
		conn.Close()
		return nil, "unavailable"
	}
	return conn, ""
}

func run(ctx context.Context, cmd string) string {
	var conn net.Conn
	var reason string
	switch {
	case cmd == "CREATE":
		conn, reason = createRoom(ctx)
	case strings.HasPrefix(cmd, "JOIN "):
		conn, reason = joinRoom(ctx, cmd[5:])
	default:
		return "missing"
	}
	if conn == nil {
		return reason
	}
	defer conn.Close()
	if ctx.Err() != nil {
		return "ended"
	}
	fmt.Println("MATCH")
	return forward(ctx, conn)
}

func main() {
	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 256), 256)
	if !input.Scan() {
		return
	}
	cmd := input.Text()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { input.Scan(); cancel() }()
	reason := run(ctx, cmd)
	if ctx.Err() != nil {
		reason = "ended"
	}
	fmt.Println("END", reason)
}
