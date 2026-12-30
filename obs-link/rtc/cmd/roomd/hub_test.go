// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"

	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
)

func TestRoomLifeCycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h := newHub(randomID())
	srv := httptest.NewTLSServer(http.HandlerFunc(h.signal))
	defer srv.Close()
	dial := func(auth string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "wss"+strings.TrimPrefix(srv.URL, "https"), &websocket.DialOptions{
			HTTPClient: srv.Client(), HTTPHeader: http.Header{"Authorization": {auth}},
		})
	}
	if _, r, err := dial("Bearer " + randomID()); err == nil || r == nil || r.StatusCode != 401 {
		t.Fatal("wrong token accepted")
	}
	read := func(c *websocket.Conn, kind string) message {
		var m message
		if err := wsjson.Read(ctx, c, &m); err != nil || m.Type != kind {
			t.Fatalf("expected %s got %s, %v", kind, m.Type, err)
		}
		return m
	}
	write := func(c *websocket.Conn, m message) {
		if err := wsjson.Write(ctx, c, m); err != nil {
			t.Fatal(err)
		}
	}
	openAs := func(auth string, m message) *websocket.Conn {
		c, _, err := dial(auth)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		write(c, m)
		return c
	}
	read(openAs("Bearer "+h.token, message{Type: "check"}), "bound")
	host := openAs("Bearer "+h.token, message{Type: "create"})
	code := read(host, "waiting").Code
	if !protocol.ValidTicket(code) {
		t.Fatal("bad code")
	}
	open := func(m message) *websocket.Conn { return openAs("Room "+code, m) }
	read(open(message{Type: "create"}), "denied")
	read(open(message{Type: "check"}), "denied")
	read(open(message{Type: "join", Code: "wrong"}), "denied")
	if _, r, err := dial("Room invalid"); err == nil || r == nil || r.StatusCode != 404 {
		t.Fatal("unknown ticket accepted")
	}
	guest := open(message{Type: "join", Code: code})
	a, b := read(host, "match"), read(guest, "match")
	if len(a.Password) != 64 || a.Password == b.Password || a.Username == b.Username {
		t.Fatal("shared relay credentials")
	}
	if _, r, err := dial("Room " + code); err == nil || r == nil || r.StatusCode != 404 {
		t.Fatal("replayed ticket accepted")
	}
	write(host, message{Type: "offer", SDP: "from host", Password: "must not forward"})
	if m := read(guest, "offer"); m.Password != "" || m.SDP != "from host" {
		t.Fatal("unexpected forwarding")
	}
	write(guest, message{Type: "answer", SDP: "from guest"})
	read(host, "answer")
	guest.CloseNow()
	if wsjson.Read(ctx, host, &message{}) == nil || ctx.Err() != nil {
		t.Fatal("peer did not close")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.credentials) != 0 || len(h.waiting) != 0 {
		t.Fatal("leaked state")
	}
}
func TestExpiry(t *testing.T) {
	h := newHub("test")
	host := &client{out: make(chan message, 3)}
	now := time.Now()
	h.match(host, message{Type: "create"}, now)
	code := (<-host.out).Code
	if h.match(&client{}, message{Type: "join", Code: code}, now.Add(protocol.Lifetime)) != "missing" {
		t.Fatal("expired room reusable")
	}
	h.remove(host)
}
func TestPrivateTargets(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "192.168.0.1", "172.16.1.1", "100.64.0.1", "224.0.0.1", "0.0.0.0", "::1"} {
		if protocol.PublicIP(net.ParseIP(s)) {
			t.Fatal("allowed", s)
		}
	}
}
func TestIdentity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if initialize(dir, "192.168.1.1") == nil {
		t.Fatal("private VPS address accepted")
	}
	if err := initialize(dir, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if initialize(dir, "127.0.0.1") == nil {
		t.Fatal("silent rotation")
	}
	host, raw, err := loadHost(dir)
	if err != nil || host.IP != "127.0.0.1" || len(host.Token) != 64 || len(raw) != 99 {
		t.Fatal("could not recover private host binding")
	}
	if _, err := os.Stat(filepath.Join(dir, "room.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected legacy client profile")
	}
	fi, err := os.Stat(filepath.Join(dir, "host.key"))
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("unsafe host key permissions")
	}
	other := filepath.Join(t.TempDir(), "another")
	if err := initialize(other, host.IP); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "host.key"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadHost(other); err == nil {
		t.Fatal("certificate mismatch accepted")
	}
}
