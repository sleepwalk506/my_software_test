// SPDX-License-Identifier: GPL-2.0-or-later
// Launched by OBS. stdin is a lifetime lease: EOF tears down the call.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"

	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/logging"
	rtc "github.com/pion/webrtc/v4"
	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
)

type message = protocol.Message

// Loopback is deliberately unavailable in the distributed helper. The
// integration runner builds a separate test binary with -X main.localTest=on.
var localTest string

func pinnedTLS(route protocol.Route) *tls.Config {
	// A self-hosted VPS may have no DNS name or public CA. Replace default
	// WebPKI verification with a mandatory pin AND normal x509 validation,
	// before sending any HTTP header. No unpinned fallback.
	return &tls.Config{MinVersion: tls.VersionTLS13, ServerName: route.IP,
		InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) != 1 || (len(route.Pin) != 12 && len(route.Pin) != 32) {
				return errPin
			}
			leaf := state.PeerCertificates[0]
			sum := sha256.Sum256(leaf.Raw)
			if subtle.ConstantTimeCompare(route.Pin, sum[:len(route.Pin)]) != 1 {
				return errPin
			}
			roots := x509.NewCertPool()
			roots.AddCert(leaf)
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: route.IP, Roots: roots}); err != nil {
				return errPin
			}
			return nil
		}}
}

var errPin = errors.New("room identity mismatch")

func dial(ctx context.Context, route protocol.Route, token, ticket string) (*websocket.Conn, string) {
	if !protocol.PublicIP(net.ParseIP(route.IP)) && !(localTest == "on" && route.IP == "127.0.0.1") {
		return nil, "address"
	}
	auth := "Room " + ticket
	if token != "" {
		if len(route.Pin) != 32 || len(token) != 64 || ticket != "" {
			return nil, "config"
		}
		auth = "Bearer " + token
	} else if !protocol.ValidTicket(ticket) || len(route.Pin) != 12 {
		return nil, "missing"
	}
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: pinnedTLS(route)},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	opts := &websocket.DialOptions{HTTPClient: httpClient, HTTPHeader: http.Header{"Authorization": {auth}}}
	t, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(t, "wss://"+route.IP+":8443/v2", opts)
	if err != nil {
		if res != nil && res.StatusCode == 429 {
			return nil, "busy"
		}
		if res != nil && res.StatusCode == 404 && ticket != "" {
			return nil, "missing"
		}
		if res != nil && res.StatusCode == 401 {
			return nil, "config"
		}
		if errors.Is(err, errPin) {
			return nil, "pin"
		}
		return nil, "network"
	}
	ws.SetReadLimit(protocol.MaxMessage)
	return ws, ""
}

func connection(cfg protocol.Route, m message) (*rtc.PeerConnection, error) {
	var se rtc.SettingEngine
	logger := logging.NewDefaultLoggerFactory()
	logger.Writer = io.Discard
	se.LoggerFactory = logger
	se.SetNetworkTypes([]rtc.NetworkType{rtc.NetworkTypeUDP4})
	se.SetICETimeouts(5*time.Second, 22*time.Second, 2*time.Second)
	se.SetSTUNGatherTimeout(2 * time.Second)
	se.SetRelayAcceptanceMinWait(1200 * time.Millisecond)
	if net.ParseIP(cfg.IP).IsLoopback() {
		se.SetIncludeLoopbackCandidate(true)
		se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		se.SetInterfaceFilter(func(name string) bool { return name == "lo" })
	}
	server := cfg.IP + ":3478"
	config := rtc.Configuration{ICEServers: []rtc.ICEServer{
		{URLs: []string{"stun:" + server}},
		{URLs: []string{"turn:" + server + "?transport=udp", "turn:" + server + "?transport=tcp"}, Username: m.Username, Credential: m.Password},
	}}
	if os.Getenv("OBS_LINK_RELAY_ONLY") == "1" {
		config.ICETransportPolicy = rtc.ICETransportPolicyRelay
	}
	return rtc.NewAPI(rtc.WithSettingEngine(se)).NewPeerConnection(config)
}

func publish(ctx context.Context, ws *websocket.Conn, pc *rtc.PeerConnection, desc rtc.SessionDescription) error {
	ready := rtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(desc); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
	case <-time.After(5 * time.Second):
		// A firewalled TURN transport must not stall otherwise viable paths.
	}
	t, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(t, ws, message{Type: desc.Type.String(), SDP: pc.LocalDescription().SDP})
}

func negotiate(ctx context.Context, ws *websocket.Conn, pc *rtc.PeerConnection, host bool) error {
	expected := rtc.SDPTypeOffer
	if host {
		offer, err := pc.CreateOffer(nil)
		if err != nil {
			return err
		}
		if err = publish(ctx, ws, pc, offer); err != nil {
			return err
		}
		expected = rtc.SDPTypeAnswer
	}
	var m message
	if err := wsjson.Read(ctx, ws, &m); err != nil {
		return err
	}
	if m.Type != expected.String() {
		return errors.New("unexpected message")
	}
	if err := pc.SetRemoteDescription(rtc.SessionDescription{Type: expected, SDP: m.SDP}); err != nil {
		return err
	}
	if !host {
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			return err
		}
		return publish(ctx, ws, pc, answer)
	}
	return nil
}

// MPEG-TS stays on loopback between libobs and this process. On the wire
// the only media path is the authenticated WebRTC DTLS/SCTP data channel.
func validTS(b []byte) bool {
	if len(b) == 0 || len(b) > 1316 || len(b)%188 != 0 {
		return false
	}
	for i := 0; i < len(b); i += 188 {
		if b[i] != 0x47 {
			return false
		}
	}
	return true
}

func media(ctx context.Context, cancel context.CancelFunc, pc *rtc.PeerConnection, d *rtc.DataChannel) {
	defer cancel()
	local := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	tx, err := net.ListenUDP("udp4", local)
	if err != nil {
		return
	}
	defer tx.Close()
	stop := context.AfterFunc(ctx, func() { tx.Close() })
	defer stop()
	reserved, err := net.ListenUDP("udp4", local)
	if err != nil {
		return
	}
	rx := reserved.LocalAddr().(*net.UDPAddr)
	reserved.Close()
	d.OnMessage(func(m rtc.DataChannelMessage) {
		if !m.IsString && validTS(m.Data) {
			_, _ = tx.WriteToUDP(m.Data, rx)
		}
	})
	pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil {
		return
	}
	path := "DIRECT"
	if pair.Local.Typ == rtc.ICECandidateTypeRelay || pair.Remote.Typ == rtc.ICECandidateTypeRelay {
		path = "RELAY"
	}
	fmt.Printf("READY %d %d %s\n", tx.LocalAddr().(*net.UDPAddr).Port, rx.Port, path)
	buf := make([]byte, 2048)
	for {
		n, from, err := tx.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if !from.IP.IsLoopback() || !validTS(buf[:n]) || d.BufferedAmount() > 96*1024 {
			continue
		}
		if d.Send(buf[:n]) != nil {
			return
		}
	}
}

func call(ctx context.Context, ws *websocket.Conn, cfg protocol.Route, m message, host bool) string {
	pc, err := connection(cfg, m)
	if err != nil {
		return "rtc"
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opened := make(chan struct{})
	var once sync.Once
	pc.OnConnectionStateChange(func(state rtc.PeerConnectionState) {
		switch state {
		case rtc.PeerConnectionStateDisconnected:
			fmt.Println("DOWN")
		case rtc.PeerConnectionStateConnected:
			fmt.Println("UP")
		case rtc.PeerConnectionStateFailed, rtc.PeerConnectionStateClosed:
			cancel()
		}
	})
	hook := func(d *rtc.DataChannel) {
		if d.Label() != "obs-link/1" {
			cancel()
			return
		}
		d.OnClose(cancel)
		d.OnOpen(func() {
			once.Do(func() { close(opened); go media(ctx, cancel, pc, d) })
		})
	}
	if host {
		lifetime := uint16(450)
		channel, err := pc.CreateDataChannel("obs-link/1", &rtc.DataChannelInit{MaxPacketLifeTime: &lifetime})
		if err != nil {
			return "rtc"
		}
		hook(channel)
	} else {
		pc.OnDataChannel(hook)
	}
	t, stop := context.WithTimeout(ctx, 20*time.Second)
	err = negotiate(t, ws, pc, host)
	stop()
	if err != nil {
		return "rtc"
	}
	go func() {
		var extra message
		_ = wsjson.Read(ctx, ws, &extra)
		cancel()
	}()
	select {
	case <-ctx.Done():
		return "rtc"
	case <-time.After(25 * time.Second):
		return "rtc"
	case <-opened:
	}
	<-ctx.Done()
	return "ended"
}

func run(ctx context.Context, cmd string) string {
	var host protocol.Host
	var err error
	var req message
	var setup string
	switch {
	case cmd == "CREATE":
		host, err = loadHost()
		if err != nil {
			return "unbound"
		}
		req.Type = "create"
	case strings.HasPrefix(cmd, "BIND "):
		setup = strings.TrimSpace(strings.TrimPrefix(cmd, "BIND "))
		host, err = protocol.ParseHost(setup)
		if err != nil {
			return "config"
		}
		req.Type = "check"
	case strings.HasPrefix(cmd, "JOIN "):
		// Never load or send this computer's own host credential for a join,
		// even if this user previously hosted on another server.
		host.Route, req.Code, err = protocol.ParseRoom(strings.TrimPrefix(cmd, "JOIN "))
		if err != nil {
			return "missing"
		}
		req.Type = "join"
	default:
		return "missing"
	}
	ws, reason := dial(ctx, host.Route, host.Token, req.Code)
	if ws == nil {
		return reason
	}
	defer ws.CloseNow()
	t, stop := context.WithTimeout(ctx, 5*time.Second)
	err = wsjson.Write(t, ws, req)
	stop()
	if err != nil {
		return "network"
	}
	wait := 10 * time.Second
	waiting := false
	for {
		var m message
		t, stop = context.WithTimeout(ctx, wait)
		err = wsjson.Read(t, ws, &m)
		stop()
		if err != nil {
			return "network"
		}
		switch m.Type {
		case "bound":
			if req.Type != "check" {
				return "network"
			}
			if saveHost(setup) != nil {
				return "store"
			}
			return "bound"
		case "waiting":
			if req.Type != "create" || waiting {
				return "network"
			}
			code, err := host.Room(m.Code)
			if err != nil {
				return "network"
			}
			fmt.Println("CODE", code)
			wait = protocol.Lifetime + 15*time.Second
			waiting = true
		case "match":
			if req.Type != "join" && !waiting {
				return "network"
			}
			fmt.Println("MATCH")
			return call(ctx, ws, host.Route, m, waiting)
		case "missing", "expired", "busy":
			return m.Type
		case "denied":
			return "config"
		default:
			return "network"
		}
	}
}
func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() {
		return
	}
	cmd := in.Text()
	go func() { in.Scan(); cancel() }()
	fmt.Println("END", run(ctx, cmd))
}
