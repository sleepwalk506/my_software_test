// SPDX-License-Identifier: GPL-2.0-or-later
package main

import (
	"github.com/sleepwalk506/my_software_test/obs-link/rtc/internal/protocol"
	"os"
	"path/filepath"
)

func hostFile() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "OBS-Link", "host-v2.dat"), nil
}

// Only called after a successful TLS pin check and host authentication.
// Atomic replacement leaves a working binding intact on a failed rebind.
func saveHost(code string) error {
	path, err := hostFile()
	if err != nil {
		return err
	}
	data, err := protect([]byte(code), true)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".host-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func loadHost() (protocol.Host, error) {
	path, err := hostFile()
	if err != nil {
		return protocol.Host{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return protocol.Host{}, err
	}
	data, err = protect(data, false)
	if err != nil {
		return protocol.Host{}, err
	}
	return protocol.ParseHost(string(data))
}
