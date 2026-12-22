package mssql

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func open(t *testing.T, cfg config.Source, dialer *sqltest.Dialer) sqltest.Client {
	t.Helper()
	cfg.Engine = config.MSSQL
	s, err := New(cfg, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return sqltest.Client{Source: s, PII: cfg.PII}
}

func TestHostNamesReachTheDialer(t *testing.T) {
	t.Parallel()
	for dsn, want := range map[string]string{
		"Server=tcp:db.does-not-resolve.internal,1500": "tcp db.does-not-resolve.internal:1500",
		"Server=10.0.0.1":  "tcp 10.0.0.1:1433",
		"Server=[::1],123": "tcp [::1]:123",
	} {
		dialer := &sqltest.Dialer{}
		err := open(t, config.Source{DSN: dsn}, dialer).Source.Ping(t.Context())
		sqltest.WantError(t, err, "connect to mssql")
		if asked := dialer.Asked(); len(asked) == 0 || asked[0] != want {
			t.Errorf("%s: dialed %q, want %s", dsn, asked, want)
		}
	}
}

func TestRefusedBeforeConnecting(t *testing.T) {
	t.Parallel()
	dialer := &sqltest.Dialer{}
	db := open(t, config.Source{}, dialer)
	for _, sql := range []string{"DELETE FROM t", "SELECT 1; SELECT 2", "SELECT 1 SHUTDOWN", "SELECT * INTO n FROM t", "SELECT NEXT VALUE FOR s", "SELECT * FROM OPENQUERY(x, 'DELETE FROM t')"} {
		_, err := db.Query(t.Context(), sql, 1)
		sqltest.WantError(t, err, "read-only")
	}
	if asked := dialer.Asked(); asked != nil {
		t.Errorf("connected to %v", asked)
	}
}

// TestSilentServer needs a server that accepts a connection and never answers.
func TestSilentServer(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dialer := &sqltest.Dialer{Target: listener.Addr().String}
	one := uint32(1)
	db := open(t, config.Source{ConnectTimeoutSeconds: &one}, dialer)
	start := time.Now()
	if err := db.Source.Ping(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if waited := time.Since(start); waited > 15*time.Second {
		t.Errorf("waited %s", waited)
	}
	if dialer.Open() != 0 {
		t.Error("the connection is still open")
	}
}

func TestCertificateIsVerified(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(nil)
	t.Cleanup(server.Close)
	authority := filepath.Join(t.TempDir(), "ca.pem")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(authority, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		options options
		refused []string
	}{
		{options: options{host: "example.com"}, refused: []string{"example.com", "TrustServerCertificateCA=", "TrustServerCertificate=true"}},
		{options: options{host: "example.com", authority: authority}},
		{options: options{host: "elsewhere.test", authority: authority}, refused: []string{"elsewhere.test"}},
		{options: options{host: "elsewhere.test", authority: authority, certificateHost: "example.com"}},
		{options: options{host: "elsewhere.test", trust: true}},
	} {
		secured, err := test.options.tls()
		if err != nil {
			t.Fatal(err)
		}
		conn, err := tls.Dial("tcp", server.Listener.Addr().String(), secured)
		if err == nil {
			_ = conn.Close()
		}
		if test.refused != nil {
			sqltest.WantError(t, err, test.refused...)
		} else if err != nil {
			t.Errorf("%+v: %v", test.options, err)
		}
	}
}

func TestWriters(t *testing.T) {
	t.Parallel()
	east := time.FixedZone("", 2*60*60)
	for _, test := range []struct {
		kind  string
		value any
		want  string
	}{
		{"MONEY", []byte("12.5000"), "12.5"},
		{"MONEY", []byte("922337203685477.5807"), `"922337203685477.5807"`},
		{"DATETIME", time.Date(2026, 1, 2, 3, 4, 5, 123e6, time.UTC), `"2026-01-02 03:04:05.123333333"`},
		{"DATETIME", time.Date(2026, 1, 2, 3, 4, 5, 997e6, time.UTC), `"2026-01-02 03:04:05.996666666"`},
		{"DATETIME", time.Date(1753, 1, 1, 0, 0, 0, 3e6, time.UTC), `"1753-01-01 00:00:00.003333333"`},
		{"DATETIMEOFFSET", time.Date(2026, 1, 2, 3, 4, 5, 0, east), `"2026-01-02T01:04:05+00:00"`},
		{"SQL_VARIANT", time.Date(2026, 1, 2, 3, 4, 5, 0, east), `"2026-01-02T01:04:05+00:00"`},
		{"DATETIME2", time.Date(2026, 1, 2, 3, 4, 5, 100, time.UTC), `"2026-01-02 03:04:05.000000100"`},
		{"HIERARCHYID", []byte("X"), `"0x58"`},
		{"UNIQUEIDENTIFIER", []byte{0x67, 0x45, 0x3e, 0x12, 0x9b, 0xe8, 0xd3, 0x12, 0xa4, 0x56, 0x42, 0x66, 0x55, 0x44, 0, 0}, `"123e4567-e89b-12d3-a456-426655440000"`},
	} {
		write, ok := writers[test.kind]
		if !ok {
			write = writeValue
		}
		out := result.New(nil)
		if err := write(out, test.value); err != nil {
			t.Error(err)
		}
		got, err := out.Finish(result.NewStore())
		if err != nil || string(got) != test.want {
			t.Errorf("%s %v: got %s, %v; want %s", test.kind, test.value, got, err, test.want)
		}
		out.Release()
	}
}
