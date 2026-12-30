// SPDX-License-Identifier: GPL-2.0-or-later
package protocol

import (
	"bytes"
	"net"
	"strings"
	"testing"
)

func TestRoomCode(t *testing.T) {
	key := NewHost(net.ParseIP("203.0.113.22"), []byte("test certificate"))
	h, err := ParseHost(key)
	if err != nil || len(key) != 99 {
		t.Fatal("host setup")
	}
	id := Ticket()
	room, err := h.Room(id)
	if err != nil || len(room) != RoomLength {
		t.Fatal("room format")
	}
	route, got, err := ParseRoom(strings.ToLower(" " + room[:8] + " -" + room[8:] + " "))
	if err != nil || got != id || route.IP != h.IP || !bytes.Equal(route.Pin, h.Pin[:12]) {
		t.Fatal("route mismatch")
	}
	if _, err := ParseHost(room); err == nil {
		t.Fatal("guest became host")
	}
	other := h
	other.Token = "another host secret"
	if r, _ := other.Room(id); r != room {
		t.Fatal("room code depends on host token")
	}
	if _, _, err := ParseRoom(key); err == nil {
		t.Fatal("setup accepted as room")
	}
	for i := range room {
		ch := "0"
		if room[i] == '0' {
			ch = "1"
		}
		if _, _, err := ParseRoom(room[:i] + ch + room[i+1:]); err == nil {
			t.Fatal("transcription error accepted")
		}
	}
}
