// SPDX-License-Identifier: AGPL-3.0-only

// Package tlscert provides the TLS certificate of the web UI. On first start
// it generates a self-signed certificate and key in the configuration
// directory; later starts reuse them.
package tlscert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/hamstor-nas/hamstor/internal/atomicfile"
)

// File names inside the configuration directory.
const (
	CertFile = "tls-cert.pem"
	KeyFile  = "tls-key.pem"
)

// File modes. The key is readable by the owner (root) only.
const (
	certMode os.FileMode = 0o644
	keyMode  os.FileMode = 0o600
)

// Validity is the lifetime of a generated certificate. Self-signed
// certificates are not subject to the browser limits for public CAs.
const Validity = 10 * 365 * 24 * time.Hour

// LoadOrCreate returns the certificate stored in dir. If neither the
// certificate nor the key exists, a new self-signed pair is generated and
// written first. The returned bool reports whether a new pair was created.
//
// If only one of the two files exists, an error is returned instead of
// overwriting it, because it may be a certificate the user put there.
func LoadOrCreate(dir string) (tls.Certificate, bool, error) {
	certPath := filepath.Join(dir, CertFile)
	keyPath := filepath.Join(dir, KeyFile)

	certExists, err := exists(certPath)
	if err != nil {
		return tls.Certificate{}, false, err
	}
	keyExists, err := exists(keyPath)
	if err != nil {
		return tls.Certificate{}, false, err
	}

	switch {
	case certExists && keyExists:
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return tls.Certificate{}, false, fmt.Errorf("load TLS certificate: %w", err)
		}
		return cert, false, nil
	case certExists || keyExists:
		return tls.Certificate{}, false, fmt.Errorf(
			"only one of %s and %s exists; provide both or remove the remaining one", certPath, keyPath)
	}

	hosts := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		hosts = append(hosts, h)
	}
	certPEM, keyPEM, err := Generate(hosts, time.Now())
	if err != nil {
		return tls.Certificate{}, false, err
	}
	// Write the key first: a crash in between leaves only the key, which
	// is reported as an error on the next start rather than silently
	// pairing a new certificate with an unknown key.
	if err := atomicfile.Write(keyPath, keyPEM, keyMode); err != nil {
		return tls.Certificate{}, false, fmt.Errorf("write TLS key: %w", err)
	}
	if err := atomicfile.Write(certPath, certPEM, certMode); err != nil {
		return tls.Certificate{}, false, fmt.Errorf("write TLS certificate: %w", err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, false, fmt.Errorf("parse generated TLS certificate: %w", err)
	}
	return cert, true, nil
}

// Generate creates a self-signed ECDSA P-256 certificate for the given host
// names, plus the loopback addresses, and returns certificate and key as PEM.
func Generate(hosts []string, now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("generate serial number: %w", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: hosts[0], Organization: []string{"hamstor self-signed"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(Validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              hosts,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal key: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("check %s: %w", path, err)
}
