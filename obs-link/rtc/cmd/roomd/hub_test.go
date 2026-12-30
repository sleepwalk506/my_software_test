// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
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
	dial := func(token string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "wss"+strings.TrimPrefix(srv.URL, "https"), &websocket.DialOptions{
			HTTPClient: srv.Client(), HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
	}
	if _, r, err := dial(randomID()); err == nil || r == nil || r.StatusCode != 401 {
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
	open := func(m message) *websocket.Conn {
		c, _, err := dial(h.token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		write(c, m)
		return c
	}
	host := open(message{Type: "create"})
	code := read(host, "waiting").Code
	if !protocol.ValidCode(code) {
		t.Fatal("bad code")
	}
	read(open(message{Type: "join", Code: "wrong"}), "missing")
	guest := open(message{Type: "join", Code: code})
	a, b := read(host, "match"), read(guest, "match")
	if len(a.Password) != 64 || a.Password == b.Password || a.Username == b.Username {
		t.Fatal("shared relay credentials")
	}
	read(open(message{Type: "join", Code: code}), "missing")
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
		if publicIP(net.ParseIP(s)) {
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
	raw, err := os.ReadFile(filepath.Join(dir, "room.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg protocol.Config
	if json.Unmarshal(raw, &cfg) != nil || strings.Contains(string(raw), "PRIVATE KEY") || len(cfg.Token) != 64 {
		t.Fatal("invalid client file")
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(cfg.Certificate))
	if _, err = cert.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: cfg.IP}); err != nil {
		t.Fatal(err)
	}
	if _, err = cert.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.2"}); err == nil {
		t.Fatal("wrong IP accepted")
	}
}
