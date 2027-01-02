package sql

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
)

type Verification uint8

const (
	VerifyNothing Verification = iota
	VerifyChain
	VerifyHost
)

const pemBoundary = "-----"

// Certificates are paths of PEM files, or the PEM text itself.
type Certificates struct {
	Authority string
	Client    string
	ClientKey string
}

// Set takes the parameters that name a certificate and ignores all others.
func (c *Certificates) Set(p Parameter) (known bool) {
	switch p.Name {
	case "sslca", "ssl-ca", "sslrootcert", "ssl-root-cert":
		c.Authority = p.Value
	case "sslcert", "ssl-cert":
		c.Client = p.Value
	case "sslkey", "ssl-key":
		c.ClientKey = p.Value
	default:
		return false
	}
	return true
}

func (c Certificates) TLS(verify Verification, serverName string) (*tls.Config, error) {
	cfg := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
	if err := c.addClient(cfg); err != nil {
		return nil, err
	}
	if verify == VerifyNothing {
		cfg.InsecureSkipVerify = true //nolint:gosec // the user asked for it in the config
		return cfg, nil
	}
	if err := c.addAuthority(cfg); err != nil {
		return nil, err
	}
	if verify == VerifyChain {
		cfg.InsecureSkipVerify = true //nolint:gosec // VerifyConnection checks the chain
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			return VerifyCertificate(state, cfg.RootCAs, "")
		}
	}
	return cfg, nil
}

func (c Certificates) addClient(cfg *tls.Config) error {
	if c.Client == "" && c.ClientKey == "" {
		return nil
	}
	if c.Client == "" || c.ClientKey == "" {
		return errors.New("a TLS client certificate and its key must be given together")
	}
	certificate, err := readPEM(c.Client)
	if err != nil {
		return fmt.Errorf("read the TLS client certificate: %w", err)
	}
	key, err := readPEM(c.ClientKey)
	if err != nil {
		return fmt.Errorf("read the TLS client key: %w", err)
	}
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		return fmt.Errorf("load the TLS client certificate: %w", err)
	}
	cfg.Certificates = []tls.Certificate{pair}
	return nil
}

func (c Certificates) addAuthority(cfg *tls.Config) error {
	roots, err := x509.SystemCertPool()
	if err != nil {
		return fmt.Errorf("load the system's TLS authorities: %w", err)
	}
	cfg.RootCAs = roots
	if c.Authority == "" {
		return nil
	}
	authority, err := readPEM(c.Authority)
	if err != nil {
		return fmt.Errorf("read the TLS authority: %w", err)
	}
	if !roots.AppendCertsFromPEM(authority) {
		return errors.New("the TLS authority holds no certificate")
	}
	return nil
}

// VerifyCertificate checks the chain of the server's certificate, and its name
// unless host is empty.
func VerifyCertificate(state tls.ConnectionState, roots *x509.CertPool, host string) error {
	intermediates := x509.NewCertPool()
	for _, certificate := range state.PeerCertificates[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, DNSName: host})
	return err
}

func readPEM(source string) ([]byte, error) {
	if strings.Contains(source, pemBoundary) {
		return []byte(source), nil
	}
	return os.ReadFile(source) //nolint:gosec // the user names the certificate files
}
