// SPDX-License-Identifier: GPL-2.0-or-later
// Launched by OBS. stdin is a lifetime lease: EOF tears down the call.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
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

func dial(ctx context.Context, cfg protocol.Config) (*websocket.Conn, string) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(cfg.Certificate)) || net.ParseIP(cfg.IP).To4() == nil || len(cfg.Token) != 64 {
		return nil, "config"
	}
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: roots}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	opts := &websocket.DialOptions{HTTPClient: httpClient, HTTPHeader: http.Header{"Authorization": {"Bearer " + cfg.Token}}}
	t, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(t, "wss://"+cfg.IP+":8443/v1", opts)
	if err != nil {
		if res != nil && res.StatusCode == 429 {
			return nil, "busy"
		}
		if res != nil && res.StatusCode == 401 {
			return nil, "config"
		}
		var verify *tls.CertificateVerificationError
		if errors.As(err, &verify) {
			return nil, "config"
		}
		return nil, "network"
	}
	ws.SetReadLimit(protocol.MaxMessage)
	return ws, ""
}

func connection(cfg protocol.Config, m message) (*rtc.PeerConnection, error) {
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
	if cfg.RelayOnly {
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

func call(ctx context.Context, ws *websocket.Conn, cfg protocol.Config, m message, host bool) string {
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
	req := message{Type: "create"}
	if cmd != "CREATE" {
		code, ok := strings.CutPrefix(cmd, "JOIN ")
		if !ok || !protocol.ValidCode(code) {
			return "missing"
		}
		req = message{Type: "join", Code: code}
	}
	path, err := os.Executable()
	if err != nil {
		return "config"
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), "room.json"))
	var cfg protocol.Config
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return "config"
	}
	ws, reason := dial(ctx, cfg)
	if ws == nil {
		return reason
	}
	defer ws.CloseNow()
	t, stop := context.WithTimeout(ctx, 10*time.Second)
	err = wsjson.Write(t, ws, req)
	stop()
	if err != nil {
		return "network"
	}
	for {
		var m message
		wait := 15 * time.Second
		if req.Type == "create" {
			wait += protocol.Lifetime
		}
		t, stop = context.WithTimeout(ctx, wait)
		err = wsjson.Read(t, ws, &m)
		stop()
		if err != nil {
			return "network"
		}
		switch m.Type {
		case "waiting":
			if !protocol.ValidCode(m.Code) {
				return "network"
			}
			fmt.Println("CODE", m.Code)
		case "match":
			fmt.Println("MATCH")
			return call(ctx, ws, cfg, m, req.Type == "create")
		case "missing", "expired", "busy":
			return m.Type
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
