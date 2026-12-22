package mysql

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func TestOptions(t *testing.T) {
	t.Parallel()

	defaults := options{host: "127.0.0.1", port: 3306, user: "root", ssl: sslPreferred, charset: "utf8mb4", timeZone: "+00:00"}
	with := func(change func(*options)) options {
		o := defaults
		change(&o)
		return o
	}
	tests := map[string]struct {
		cfg  config.Source
		want options
	}{
		"defaults": {config.Source{}, defaults},
		"fields": {
			config.Source{Host: "h", Port: 1, User: "u", Password: "p", Database: "d", ReadOnly: true},
			with(func(o *options) {
				o.host, o.port, o.user, o.password, o.database, o.readOnly = "h", 1, "u", "p", "d", true
			}),
		},
		"dsn": {
			config.Source{DSN: "mariadb://u:p%40@h:1/d"},
			with(func(o *options) { o.host, o.port, o.user, o.password, o.database = "h", 1, "u", "p@", "d" }),
		},
		"parameters": {
			config.Source{DSN: "mysql://h?ssl-mode=VERIFY_CA&ssl-ca=/ca&sslcert=/c&ssl-key=/k&charset=utf8&collation=utf8_bin&timezone=%2B01:00" +
				"&socket=/s&tls-sni-servername=n&statement-cache-capacity=5&unknown=x"},
			with(func(o *options) {
				o.host, o.ssl, o.charset, o.collation, o.timeZone, o.socket, o.serverName = "h", sslVerifyCA, "utf8", "utf8_bin", "+01:00", "/s", "n"
				o.certificates = sql.Certificates{Authority: "/ca", Client: "/c", ClientKey: "/k"}
			}),
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Engine = config.MySQL
			if got, err := newOptions(tc.cfg); err != nil || got != tc.want {
				t.Errorf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
	for _, query := range []string{"ssl-mode=x", "statement-cache-capacity=-1"} {
		_, err := newOptions(config.Source{Engine: config.MariaDB, DSN: "mysql://u:hunter2@h?" + query})
		name, _, _ := strings.Cut(query, "=")
		sqltest.WantError(t, err, "parse the mariadb dsn", "`"+name+"`")
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
}

func TestSessionStatements(t *testing.T) {
	t.Parallel()
	o := options{charset: "utf8mb4", timeZone: `x\'; DROP`, collation: "utf8mb4_bin", readOnly: true}
	want := []string{
		`SET sql_mode=(SELECT CONCAT(@@sql_mode, ',PIPES_AS_CONCAT,NO_ENGINE_SUBSTITUTION')), time_zone='x\\''; DROP', NAMES 'utf8mb4' COLLATE 'utf8mb4_bin'`,
		"SET SESSION TRANSACTION READ ONLY",
	}
	if got := o.sessionStatements(); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDriverConfig(t *testing.T) {
	t.Parallel()
	for mode, want := range map[sslMode]struct{ tls, fallback bool }{
		sslDisabled: {false, false}, sslPreferred: {true, true}, sslRequired: {true, false}, sslVerifyIdentity: {true, false},
	} {
		c, err := options{host: "h", ssl: mode}.driverConfig(new(sqltest.Dialer))
		if err != nil {
			t.Fatal(err)
		}
		if (c.TLS != nil) != want.tls || c.AllowFallbackToPlaintext != want.fallback {
			t.Errorf("mode %d: TLS %v, fallback %t", mode, c.TLS, c.AllowFallbackToPlaintext)
		}
		if c.MultiStatements || c.AllowAllFiles || c.AllowCleartextPasswords || c.AllowOldPasswords {
			t.Errorf("mode %d allows something unsafe: %+v", mode, c)
		}
	}
}

func TestDialsTheConfiguredName(t *testing.T) {
	t.Parallel()
	for cfg, want := range map[*config.Source]string{
		{Host: "db.internal", Port: 6000}:           "tcp db.internal:6000",
		{DSN: "mysql://u:p@db.internal/x"}:          "tcp db.internal:3306",
		{DSN: "mysql://[::1]:1/x"}:                  "tcp [::1]:1",
		{DSN: "mysql://h/x?socket=/run/mysql.sock"}: "unix /run/mysql.sock",
	} {
		cfg.Engine = config.MySQL
		dialer := new(sqltest.Dialer)
		s, err := New(*cfg, dialer, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		_, err = sqltest.Client{Source: s}.Query(t.Context(), "DELETE FROM t", 1)
		sqltest.WantError(t, err, "use execute")
		if asked := dialer.Asked(); len(asked) > 0 {
			t.Errorf("dialed %q before there was anything to read", asked)
		}
		sqltest.WantError(t, s.Ping(t.Context()), "connect to mysql")
		if asked := dialer.Asked(); !slices.Equal(asked, []string{want}) {
			t.Errorf("dialed %q, want %q", asked, want)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}

// silentDialer connects to a server that never greets.
type silentDialer struct{}

func (silentDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	client, _ := net.Pipe()
	return client, nil
}
func (silentDialer) Close() error { return nil }

func TestConnectTimeout(t *testing.T) {
	t.Parallel()
	seconds := uint32(1)
	s, err := New(config.Source{Engine: config.MySQL, ConnectTimeoutSeconds: &seconds}, silentDialer{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	started := time.Now()
	if err := s.Ping(t.Context()); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 5*time.Second {
		t.Errorf("%v after %s", err, time.Since(started))
	}
}
