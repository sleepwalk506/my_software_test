// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMediaFraming(t *testing.T) {
	b := make([]byte, 188*8)
	for k := 0; k < len(b); k += 188 {
		b[k] = 0x47
	}
	if !validTS(b[:188*6]) || validTS(nil) || validTS(b) || validTS(b[:187]) {
		t.Fatal("bad packet length check")
	}
	b[188] = 0
	if validTS(b[:376]) {
		t.Fatal("invalid TS sync accepted")
	}
}

func TestPinBeforeAuthentication(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	leaf := srv.Certificate()
	fp := sha256.Sum256(leaf.Raw)
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}
	for _, n := range []int{12, 32} {
		route := protocol.Route{IP: "127.0.0.1", Pin: fp[:n]}
		if pinnedTLS(route).VerifyConnection(state) != nil {
			t.Fatal("pinned certificate rejected")
		}
		route.IP = "127.0.0.2"
		if pinnedTLS(route).VerifyConnection(state) == nil {
			t.Fatal("wrong IP accepted")
		}
		route.IP = "127.0.0.1"
		route.Pin = make([]byte, n)
		if pinnedTLS(route).VerifyConnection(state) == nil {
			t.Fatal("wrong pin accepted")
		}
	}
	if pinnedTLS(protocol.Route{IP: "127.0.0.1"}).VerifyConnection(state) == nil {
		t.Fatal("empty pin accepted")
	}
	for _, ip := range []string{"127.0.0.1", "192.168.1.1", "169.254.169.254"} {
		if _, why := dial(t.Context(), protocol.Route{IP: ip}, "", ""); why != "address" {
			t.Fatal("private route accepted")
		}
	}
}
