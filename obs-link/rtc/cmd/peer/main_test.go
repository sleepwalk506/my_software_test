// SPDX-License-Identifier: GPL-2.0-or-later
package main

import "testing"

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
