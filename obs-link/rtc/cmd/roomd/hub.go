// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"context"

	"crypto/subtle"

	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/turn/v5"
	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
	"golang.org/x/time/rate"
)

type message = protocol.Message
type client struct {
	stop                    context.CancelFunc
	out                     chan message
	peer                    *client
	code, user              string
	expires                 time.Time
	host, offered, answered bool
}
type hub struct {
	mu          sync.Mutex
	token       string
	waiting     map[string]*client
	credentials map[string][]byte
	limit       *rate.Limiter
	slots       chan struct{}
}

func newHub(token string) *hub {
	return &hub{token: token, waiting: make(map[string]*client), credentials: make(map[string][]byte),
		limit: rate.NewLimiter(2, 12), slots: make(chan struct{}, 12)}
}

const realm = "obs-link"

func (h *hub) startRelay(bind, ip string) (*turn.Server, error) {
	addr := net.JoinHostPort(bind, "3478")
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, err
	}
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		udp.Close()
		return nil, err
	}
	gen := func() *turn.RelayAddressGeneratorPortRange {
		return &turn.RelayAddressGeneratorPortRange{RelayAddress: net.ParseIP(ip).To4(), Address: bind, MinPort: 49160, MaxPort: 49200}
	}
	allow := func(_ net.Addr, peer net.IP) bool {
		if bind == "127.0.0.1" {
			return peer.IsLoopback()
		}
		return protocol.PublicIP(peer)
	}
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: realm, AuthHandler: func(a *turn.RequestAttributes) (string, []byte, bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			key, ok := h.credentials[a.Username]
			return a.Username, key, ok && a.Realm == realm
		},
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp, RelayAddressGenerator: gen(), PermissionHandler: allow}},
		ListenerConfigs:   []turn.ListenerConfig{{Listener: tcp, RelayAddressGenerator: gen(), PermissionHandler: allow}},
	})
	if err != nil {
		udp.Close()
		tcp.Close()
	}
	return server, err
}

// Matching and removal are atomic. TURN credentials exist only for the
// lifetime of an authenticated pair, never in the Windows installer.
func (h *hub) match(c *client, req message, now time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch req.Type {
	case "create":
		for {
			code := protocol.Ticket()
			if h.waiting[code] != nil {
				continue
			}
			h.waiting[code] = c
			c.host, c.code, c.expires = true, code, now.Add(protocol.Lifetime)
			c.out <- message{Type: "waiting", Code: code}
			return ""
		}
	case "join":
		host := h.waiting[req.Code]
		if !protocol.ValidTicket(req.Code) || host == nil || !now.Before(host.expires) {
			return "missing"
		}
		delete(h.waiting, req.Code)
		host.peer, c.peer = c, host
		for _, p := range []*client{host, c} {
			p.user = randomID()
			password := randomID()
			h.credentials[p.user] = turn.GenerateAuthKey(p.user, realm, password)
			p.out <- message{Type: "match", Username: p.user, Password: password}
		}
		return ""
	default:
		return "invalid"
	}
}
func (h *hub) forward(c *client, m message) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.peer == nil || len(m.SDP) == 0 || len(m.SDP) > 48000 {
		return false
	}
	switch {
	case c.host && !c.offered && m.Type == "offer":
		c.offered = true
	case !c.host && c.peer.offered && !c.answered && m.Type == "answer":
		c.answered = true
	default:
		return false
	}
	c.peer.out <- message{Type: m.Type, SDP: m.SDP}
	return true
}
func (h *hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting[c.code] == c {
		delete(h.waiting, c.code)
	}
	delete(h.credentials, c.user)
	if c.peer != nil {
		delete(h.credentials, c.peer.user)
		c.peer.stop()
	}
}
func send(ctx context.Context, ws *websocket.Conn, m message) error {
	t, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(t, ws, m)
}

func (h *hub) signal(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	token, hasToken := strings.CutPrefix(auth, "Bearer ")
	host := hasToken && subtle.ConstantTimeCompare([]byte(token), []byte(h.token)) == 1
	ticket, guest := strings.CutPrefix(auth, "Room ")
	if !host && !guest {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Reject stale or unknown tickets before reserving a WebSocket slot.
	// The match step rechecks and consumes the ticket atomically.
	if guest {
		h.mu.Lock()
		owner := h.waiting[ticket]
		active := owner != nil && time.Now().Before(owner.expires)
		h.mu.Unlock()
		if !active {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
	}
	if !h.limit.Allow() {
		http.Error(w, "busy", 429)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		http.Error(w, "busy", 429)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(protocol.MaxMessage)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	first, stop := context.WithTimeout(ctx, 8*time.Second)
	var req message
	err = wsjson.Read(first, ws, &req)
	stop()
	if err != nil {
		return
	}
	// The transport role, not a peer-supplied message, controls access.
	if host && req.Type == "check" {
		send(ctx, ws, message{Type: "bound"})
		return
	}
	if (guest && (req.Type != "join" || req.Code != ticket)) || (host && req.Type != "create") {
		send(ctx, ws, message{Type: "denied"})
		return
	}
	// Only waiting, match and a single offer or answer can be queued.
	c := &client{stop: cancel, out: make(chan message, 3)}
	if reason := h.match(c, req, time.Now()); reason != "" {
		send(ctx, ws, message{Type: reason})
		return
	}
	defer h.remove(c)
	go func() {
		defer cancel()
		for {
			var m message
			if wsjson.Read(ctx, ws, &m) != nil || !h.forward(c, m) {
				return
			}
		}
	}()
	ttl := time.NewTimer(protocol.Lifetime)
	defer ttl.Stop()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-c.out:
			if m.Type == "match" {
				ttl.Stop()
			}
			if send(ctx, ws, m) != nil {
				return
			}
		case <-ttl.C:
			h.mu.Lock()
			expired := c.peer == nil
			if expired && h.waiting[c.code] == c {
				delete(h.waiting, c.code)
			}
			h.mu.Unlock()
			if expired {
				send(ctx, ws, message{Type: "expired"})
				return
			}
		case <-ping.C:
			t, stop := context.WithTimeout(ctx, 6*time.Second)
			err = ws.Ping(t)
			stop()
			if err != nil {
				return
			}
		}
	}
}
