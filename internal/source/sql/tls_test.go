package sql

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type identity struct {
	certificate *x509.Certificate
	pair        tls.Certificate
	pem, key    string
}

func issue(t *testing.T, name string, parent *identity) identity {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: parent == nil, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	issuer, signer := template, any(key)
	if parent != nil {
		issuer, signer = parent.certificate, parent.pair.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return identity{
		certificate: certificate,
		pair:        tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem:         string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		key:         string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})),
	}
}

func handshake(server tls.Certificate, client *tls.Config) error {
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	go func() {
		_ = tls.Server(far, &tls.Config{Certificates: []tls.Certificate{server}, SessionTicketsDisabled: true}).Handshake()
	}()
	return tls.Client(near, client).Handshake()
}

func TestTLSVerification(t *testing.T) {
	t.Parallel()

	authority := issue(t, "authority", nil)
	server := issue(t, "db.example.com", &authority)
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, []byte(authority.pem), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		verify    Verification
		authority string
		host      string
		accepted  bool
	}{
		"nothing is verified":     {VerifyNothing, "", "other", true},
		"chain of an unknown CA":  {VerifyChain, "", "db.example.com", false},
		"chain with another host": {VerifyChain, file, "other", true},
		"host":                    {VerifyHost, file, "db.example.com", true},
		"host from PEM text":      {VerifyHost, authority.pem, "db.example.com", true},
		"another host":            {VerifyHost, file, "other", false},
		"host of an unknown CA":   {VerifyHost, "", "db.example.com", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, err := Certificates{Authority: tc.authority}.TLS(tc.verify, tc.host)
			if err != nil {
				t.Fatal(err)
			}
			if err := handshake(server.pair, client); (err == nil) != tc.accepted {
				t.Errorf("handshake = %v, want accepted = %t", err, tc.accepted)
			}
		})
	}
}

func TestTLSClientCertificate(t *testing.T) {
	t.Parallel()

	client := issue(t, "client", nil)
	cfg, err := Certificates{Client: client.pem, ClientKey: client.key}.TLS(VerifyNothing, "h")
	if err != nil || len(cfg.Certificates) != 1 {
		t.Errorf("TLS = %v, %v", cfg, err)
	}
	for name, certificates := range map[string]Certificates{
		"certificate without key": {Client: client.pem},
		"key without certificate": {ClientKey: client.key},
		"missing file":            {Client: "/nope", ClientKey: client.key},
		"no certificate":          {Client: client.key, ClientKey: client.key},
	} {
		if _, err := certificates.TLS(VerifyNothing, "h"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
