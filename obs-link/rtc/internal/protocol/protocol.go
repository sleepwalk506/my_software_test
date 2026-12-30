// SPDX-License-Identifier: GPL-2.0-or-later
package protocol

import "time"

const Lifetime = 5 * time.Minute
const MaxMessage = 65536
const Digits = 12

type Config struct {
	IP          string
	Token       string
	Certificate string
	RelayOnly   bool `json:",omitempty"`
}
type Message struct {
	Type     string
	Code     string `json:",omitempty"`
	SDP      string `json:",omitempty"`
	Username string `json:",omitempty"`
	Password string `json:",omitempty"`
}

func ValidCode(s string) bool {
	if len(s) != Digits {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
