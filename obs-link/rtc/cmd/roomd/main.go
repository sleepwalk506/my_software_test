// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"archive/zip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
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
	"time"

	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
)

func randomID() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Never export the signing key to either peer. Both installations trust only
// this certificate and use the same random admission token.
func initialize(dir, address string) error {
	ip := net.ParseIP(address).To4()
	if ip == nil || (!ip.IsLoopback() && !publicIP(ip)) {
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
	data, err := json.Marshal(protocol.Config{IP: ip.String(), Token: randomID(), Certificate: string(pub)})
	if err != nil {
		return err
	}
	// Refuse to silently rotate the installed certificate or admission token.
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	for file, content := range map[string][]byte{"room.json": data, "server.crt": pub, "server.key": priv} {
		if err = os.WriteFile(filepath.Join(dir, file), content, 0600); err != nil {
			return err
		}
	}
	return nil
}

const binDir = "obs-link/bin/64bit/"

func bundle(tmpl, out string, config []byte) error {
	src, err := zip.OpenReader(tmpl)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(out), ".room*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	dst := zip.NewWriter(tmp)
	found := map[string]bool{}
	for _, entry := range src.File {
		if !filepath.IsLocal(entry.Name) || entry.Name == binDir+"room.json" || found[entry.Name] {
			return errors.New("invalid template entry")
		}
		found[entry.Name] = true
		// A deflated empty directory may have non-zero compressed size.
		// Recreate it rather than copying those bytes into a directory.
		if entry.FileInfo().IsDir() {
			if _, err = dst.Create(entry.Name); err != nil {
				return err
			}
			continue
		}
		if err = dst.Copy(entry); err != nil {
			return err
		}
	}
	if !found[binDir+"obs-link.dll"] || !found[binDir+"obs-link-rtc.exe"] {
		return errors.New("incomplete plugin template")
	}
	w, err := dst.Create(binDir + "room.json")
	if err != nil {
		return err
	}
	if _, err = w.Write(config); err != nil {
		return err
	}
	if err = dst.Close(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

func run() error {
	dir := flag.String("dir", "state", "private state directory")
	ip := flag.String("ip", "", "public IPv4 (init)")
	bind := flag.String("bind", "127.0.0.1", "local listen address (serve)")
	tmpl := flag.String("template", "windows-template.zip", "plugin template")
	output := flag.String("out", "obs-link-invite.zip", "configured client archive")
	flag.Parse()
	action := flag.Arg(0)
	if action == "init" {
		return initialize(*dir, *ip)
	}
	raw, err := os.ReadFile(filepath.Join(*dir, "room.json"))
	if err != nil {
		return err
	}
	var cfg protocol.Config
	if json.Unmarshal(raw, &cfg) != nil || len(cfg.Token) != 64 || net.ParseIP(cfg.IP).To4() == nil {
		return errors.New("invalid server config")
	}
	if *ip != "" && *ip != cfg.IP {
		return errors.New("existing state uses another IP; see deployment guide")
	}
	switch action {
	case "bundle":
		return bundle(*tmpl, *output, raw)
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
		mux.HandleFunc("GET /v1", h.signal)
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
		server := http.Server{Addr: net.JoinHostPort(*bind, "8443"), Handler: mux, ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13}}
		fmt.Println("OBS Link listening on", server.Addr)
		return server.ListenAndServeTLS(filepath.Join(*dir, "server.crt"), filepath.Join(*dir, "server.key"))
	default:
		return errors.New("choose init, bundle or serve")
	}
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
