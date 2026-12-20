// SPDX-License-Identifier: AGPL-3.0-only

package config

import "testing"

func TestResolveListenPrecedence(t *testing.T) {
	fromConfig := Server{BindAddress: "127.0.0.1", Port: 9443}

	// Flag given: it wins over the config file.
	addr, src, err := ResolveListen("[::1]:7443", true, fromConfig)
	if err != nil || addr != "[::1]:7443" || src != SourceFlag {
		t.Errorf("flag: got %q %q %v", addr, src, err)
	}

	// No flag: the config file value.
	addr, src, err = ResolveListen(":8443", false, fromConfig)
	if err != nil || addr != "127.0.0.1:9443" || src != SourceConfig {
		t.Errorf("config: got %q %q %v", addr, src, err)
	}

	// Neither flag nor key in the file: the default (filled in by Load).
	addr, _, _ = ResolveListen("", false, Default().Server)
	if addr != ":8443" {
		t.Errorf("default: got %q, want :8443", addr)
	}
}

func TestValidateListen(t *testing.T) {
	valid := []string{":8443", "0.0.0.0:443", "192.0.2.1:8443", "[::]:8443", "[::1]:1"}
	for _, a := range valid {
		if err := ValidateListen(a); err != nil {
			t.Errorf("ValidateListen(%q) = %v, want nil", a, err)
		}
	}
	invalid := []string{"", "8443", ":0", ":65536", ":http", "nas.example:8443", "::1:8443"}
	for _, a := range invalid {
		if err := ValidateListen(a); err == nil {
			t.Errorf("ValidateListen(%q) = nil, want an error", a)
		}
	}
}
