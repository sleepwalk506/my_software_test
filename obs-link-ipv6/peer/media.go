// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"time"
)

const (
	tsSize   = 188
	maxMedia = 6 * tsSize
	header   = 8
	reorder  = 32 * time.Millisecond
	pulse    = 1
	hangup   = 2
)

func validTS(data []byte) bool {
	if len(data) == 0 || len(data) > maxMedia || len(data)%tsSize != 0 {
		return false
	}
	for i := 0; i < len(data); i += tsSize {
		if data[i] != 0x47 {
			return false
		}
	}
	return true
}

type packet struct {
	data []byte
	at   time.Time
}

type jitter struct {
	next    uint64
	pending map[uint64]packet
}

func (j *jitter) push(p packet) {
	if len(p.data) <= header || !validTS(p.data[header:]) {
		return
	}
	n := binary.BigEndian.Uint64(p.data)
	if n < j.next || n == ^uint64(0) {
		return
	}
	if _, dup := j.pending[n]; dup {
		return
	}
	p.data = p.data[header:]
	j.pending[n] = p
}

func (j *jitter) pop(now time.Time) []byte {
	if len(j.pending) == 0 {
		return nil
	}
	first := ^uint64(0)
	for n := range j.pending {
		if n < first {
			first = n
		}
	}
	p := j.pending[first]
	if first > j.next && len(j.pending) < 32 && now.Sub(p.at) < reorder {
		return nil
	}
	delete(j.pending, first)
	j.next = first + 1
	return p.data
}

// Each reader is stopped by cancellation and socket close. One writer
// serializes control and media records on the authenticated DTLS session.
func readPackets(ctx context.Context, src net.Conn, out chan<- packet) {
	defer close(out)
	var buf [2048]byte
	for {
		n, err := src.Read(buf[:])
		if err != nil {
			return
		}
		p := packet{append([]byte(nil), buf[:n]...), time.Now()}
		select {
		case out <- p:
		case <-ctx.Done():
			return
		}
	}
}

func loopback() (*net.UDPConn, error) {
	return net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
}

func forward(parent context.Context, conn net.Conn) string {
	fromOBS, err := loopback()
	if err != nil {
		return "media"
	}
	defer fromOBS.Close()
	toOBS, err := loopback()
	if err != nil {
		return "media"
	}
	defer toOBS.Close()
	reserved, err := loopback()
	if err != nil {
		return "media"
	}
	dst := reserved.LocalAddr().(*net.UDPAddr)
	reserved.Close() // FFmpeg binds this loopback port after READY.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	remote := make(chan packet, 32)
	local := make(chan packet, 16)
	go readPackets(ctx, conn, remote)
	go readPackets(ctx, fromOBS, local)
	fmt.Println("READY", fromOBS.LocalAddr().(*net.UDPAddr).Port, dst.Port)
	seq := uint64(0)
	var buf [header + maxMedia]byte
	j := jitter{pending: make(map[uint64]packet)}
	last := time.Now()
	down := false
	tick := time.NewTicker(time.Second)
	flush := time.NewTicker(8 * time.Millisecond)
	defer tick.Stop()
	defer flush.Stop()
	for {
		select {
		case <-ctx.Done():
			conn.SetWriteDeadline(time.Now().Add(150 * time.Millisecond))
			conn.Write([]byte{hangup})
			return "ended"
		case <-tick.C:
			age := time.Since(last)
			if age > 20*time.Second {
				return "lost"
			}
			if age > 4*time.Second && !down {
				down = true
				fmt.Println("DOWN")
			}
			if _, err = conn.Write([]byte{pulse}); err != nil {
				return "ended"
			}
		case p, ok := <-remote:
			if !ok {
				return "ended"
			}
			if len(p.data) == 1 && p.data[0] == hangup {
				return "ended"
			}
			if len(p.data) == 1 && p.data[0] == pulse {
				last = p.at
				if down {
					down = false
					fmt.Println("UP")
				}
			} else {
				j.push(p)
			}
		case p, ok := <-local:
			if !ok {
				return "media"
			}
			if down || !validTS(p.data) || time.Since(p.at) > 200*time.Millisecond {
				continue
			}
			binary.BigEndian.PutUint64(buf[:], seq)
			seq++
			n := copy(buf[header:], p.data)
			if _, err = conn.Write(buf[:header+n]); err != nil {
				return "ended"
			}
		case <-flush.C:
		}
		now := time.Now()
		for data := j.pop(now); data != nil; data = j.pop(now) {
			// The receiver can briefly be absent during OBS startup.
			_, _ = toOBS.WriteToUDP(data, dst)
		}
	}
}
