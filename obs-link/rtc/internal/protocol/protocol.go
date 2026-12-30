// SPDX-License-Identifier: GPL-2.0-or-later
package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"net"
	"strings"
	"time"
)

const Lifetime = 5 * time.Minute
const MaxMessage = 65536
const RoomLength = 40
const HostPrefix = "OBS2-"

// A guest receives the route and a single-use ticket, never the host secret.
type Route struct {
	IP  string
	Pin []byte
}
type Host struct {
	Route
	Token string
}
type Message struct {
	Type     string
	Code     string `json:",omitempty"`
	SDP      string `json:",omitempty"`
	Username string `json:",omitempty"`
	Password string `json:",omitempty"`
}

var invalid = errors.New("invalid OBS Link code")
var symbols = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

func PublicIP(ip net.IP) bool {
	v := ip.To4()
	return v != nil && v.IsGlobalUnicast() && !v.IsPrivate() && v[0] != 0 && v[0] < 224 &&
		!(v[0] == 100 && v[1]&192 == 64) && !(v[0] == 198 && v[1]&254 == 18)
}

// CRC identifies transcription mistakes only. Authentication uses the pinned
// certificate, host secret and random single-use ticket.
func checked(data []byte) []byte {
	return binary.BigEndian.AppendUint16(data, uint16(crc32.ChecksumIEEE(data)))
}
func valid(data []byte, n int) bool {
	return len(data) == n && binary.BigEndian.Uint16(data[n-2:]) == uint16(crc32.ChecksumIEEE(data[:n-2]))
}

func NewHost(ip net.IP, der []byte) string {
	sum := sha256.Sum256(der)
	secret := make([]byte, 32)
	rand.Read(secret)
	b := append(ip.To4(), sum[:]...)
	b = append(b, secret...)
	return HostPrefix + base64.RawURLEncoding.EncodeToString(checked(b))
}
func ParseHost(s string) (Host, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(s), HostPrefix)
	if !ok || len(raw) != 94 {
		return Host{}, invalid
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil || !valid(b, 70) {
		return Host{}, invalid
	}
	return Host{Route{net.IP(b[:4]).String(), b[4:36]}, hex.EncodeToString(b[36:68])}, nil
}

func Ticket() string {
	var b [7]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
func ValidTicket(s string) bool {
	if len(s) != 14 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// 4-byte IPv4, 96-bit SHA-256 certificate pin, 56-bit ticket and 2-byte CRC.
// Fixed port and an IPv4 literal prevent a code from specifying arbitrary URLs.
func (h Host) Room(ticket string) (string, error) {
	ip := net.ParseIP(h.IP).To4()
	if ip == nil || len(h.Pin) != 32 || !ValidTicket(ticket) {
		return "", invalid
	}
	id, _ := hex.DecodeString(ticket)
	b := append(ip, h.Pin[:12]...)
	b = append(b, id...)
	return symbols.EncodeToString(checked(b)), nil
}
func ParseRoom(s string) (Route, string, error) {
	if len(s) > 96 {
		return Route{}, "", invalid
	}
	s = strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(strings.ToUpper(strings.TrimSpace(s)))
	if len(s) != RoomLength {
		return Route{}, "", invalid
	}
	b, err := symbols.DecodeString(s)
	if err != nil || !valid(b, 25) {
		return Route{}, "", invalid
	}
	return Route{net.IP(b[:4]).String(), b[4:16]}, hex.EncodeToString(b[16:23]), nil
}
