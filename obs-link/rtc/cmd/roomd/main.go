// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
)

func randomID() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func initialize(dir, address string) error {
	ip := net.ParseIP(address).To4()
	if ip == nil || (ip.String() != "127.0.0.1" && !protocol.PublicIP(ip)) {
		return errors.New("expected public IPv4")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: serial, IPAddresses: []net.IP{ip}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.AddDate(3, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	priv := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	data := []byte(protocol.NewHost(ip, der))
	// Refuse to silently rotate the installed certificate or admission token.
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	for file, content := range map[string][]byte{"host.key": data, "server.crt": pub, "server.key": priv} {
		if err = os.WriteFile(filepath.Join(dir, file), content, 0600); err != nil {
			return err
		}
	}
	return nil
}

func loadHost(dir string) (protocol.Host, string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "host.key"))
	if err != nil {
		return protocol.Host{}, "", err
	}
	code := strings.TrimSpace(string(raw))
	host, err := protocol.ParseHost(code)
	if err != nil {
		return protocol.Host{}, "", err
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	if err != nil {
		return protocol.Host{}, "", err
	}
	hash := sha256.Sum256(cert.Certificate[0])
	if !bytes.Equal(hash[:], host.Pin) || cert.Leaf.VerifyHostname(host.IP) != nil || !time.Now().Before(cert.Leaf.NotAfter) {
		return protocol.Host{}, "", errors.New("invalid or expired server identity")
	}
	return host, code, nil
}

func run() error {
	dir := flag.String("dir", "state", "private state directory")
	ip := flag.String("ip", "", "public IPv4")
	bind := flag.String("bind", "127.0.0.1", "local listen address")
	flag.Parse()
	action := flag.Arg(0)
	if action == "init" {
		return initialize(*dir, *ip)
	}
	cfg, setup, err := loadHost(*dir)
	if err != nil {
		return err
	}
	if *ip != "" && *ip != cfg.IP {
		return errors.New("existing state uses another IP")
	}
	switch action {
	case "host-code":
		fmt.Println(setup)
		return nil
	case "check":
		return nil
	case "serve":
		if net.ParseIP(*bind).To4() == nil || (net.ParseIP(cfg.IP).IsLoopback() && *bind != "127.0.0.1") {
			return errors.New("invalid bind address")
		}
		h := newHub(cfg.Token)
		relay, err := h.startRelay(*bind, cfg.IP)
		if err != nil {
			return err
		}
		defer relay.Close()
		mux := http.NewServeMux()
		mux.HandleFunc("GET /v2", h.signal)
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
		server := http.Server{Addr: net.JoinHostPort(*bind, "8443"), Handler: mux, ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13}}
		fmt.Println("OBS Link listening on", server.Addr)
		return server.ListenAndServeTLS(filepath.Join(*dir, "server.crt"), filepath.Join(*dir, "server.key"))
	default:
		return errors.New("choose init, check, host-code or serve")
	}
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
