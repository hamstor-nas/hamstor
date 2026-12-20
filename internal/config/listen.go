// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"fmt"
	"net"
	"strconv"
)

// Sources of the listen address, for logging.
const (
	SourceFlag   = "flag"
	SourceConfig = "config"
)

// ResolveListen returns the address for the HTTPS server. Precedence:
// the --listen flag (if given) > config.json > built-in default. The default
// is already part of the loaded configuration (Default fills missing keys).
func ResolveListen(flagValue string, flagSet bool, srv Server) (addr, source string, err error) {
	if !flagSet {
		return srv.ListenAddress(), SourceConfig, nil
	}
	if err := ValidateListen(flagValue); err != nil {
		return "", "", fmt.Errorf("--listen: %w", err)
	}
	return flagValue, SourceFlag, nil
}

// ValidateListen checks an address of the form [ip]:port.
func ValidateListen(addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("must have the form [ip]:port (got %q)", addr)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("host must be an IP address or empty for all interfaces (got %q)", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > maxPort {
		return fmt.Errorf("port must be between 1 and %d (got %q)", maxPort, portStr)
	}
	return nil
}
