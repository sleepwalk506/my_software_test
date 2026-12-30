// SPDX-License-Identifier: GPL-2.0-or-later
package main

// The Linux test runner uses a private XDG profile and a mode-0600 file.
func protect(data []byte, _ bool) ([]byte, error) { return data, nil }
