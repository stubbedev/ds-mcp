package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func fakeEnvironment(home string, variables map[string]string, sockets ...string) environment {
	return environment{
		Lookup:   func(name string) (string, bool) { v, ok := variables[name]; return v, ok },
		HomeDir:  func() (string, error) { return home, nil },
		userName: func() (string, error) { return "me", nil },
		exists:   func(path string) bool { return slices.Contains(sockets, path) },
	}
}

func TestOptions(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cfg       config.Source
		variables map[string]string
		sockets   []string
		want      options
	}{
		"defaults": {
			want: options{host: "127.0.0.1", port: 5432, user: "me", ssl: sslPrefer},
		},
		"fields beat the environment": {
			cfg:       config.Source{Host: "h", Port: 1, User: "u", Password: "p", Database: "d"},
			variables: map[string]string{"PGHOST": "x", "PGHOSTADDR": "::1", "PGPORT": "9", "PGUSER": "x", "PGPASSWORD": "x", "PGDATABASE": "x"},
			want:      options{host: "h", port: 1, user: "u", password: "p", database: "d", ssl: sslPrefer},
		},
		"environment fills a DSN": {
			cfg: config.Source{DSN: "postgres://"},
			variables: map[string]string{
				"PGHOST": "h", "PGHOSTADDR": "::1", "PGPORT": "9", "PGUSER": "u", "PGPASSWORD": "p", "PGDATABASE": "d",
				"PGSSLMODE": "Require", "PGAPPNAME": "a", "PGOPTIONS": "-c x=1",
			},
			want: options{host: "h", hostAddress: "::1", port: 9, user: "u", password: "p", database: "d", ssl: sslRequire, application: "a", startup: []string{"-c x=1"}},
		},
		"DSN beats the environment": {
			cfg:       config.Source{DSN: "postgresql://u:p%40@h:1/d?sslmode=VERIFY-FULL&application_name=a+b"},
			variables: map[string]string{"PGHOST": "x", "PGHOSTADDR": "::1", "PGPORT": "9", "PGUSER": "x", "PGPASSWORD": "x", "PGDATABASE": "x", "PGSSLMODE": "disable"},
			want:      options{host: "h", port: 1, user: "u", password: "p@", database: "d", ssl: sslVerifyFull, application: "a b"},
		},
		"parameters": {
			cfg: config.Source{ReadOnly: true, DSN: "postgres://x@x/x?host=h&port=1&user=u&password=p&dbname=d&hostaddr=10.0.0.1&ssl-mode=allow" +
				"&statement-cache-capacity=0&options=-c%20a=1&options[search_path]=s%20t"},
			want: options{
				host: "h", port: 1, user: "u", password: "p", database: "d", hostAddress: "10.0.0.1", ssl: sslDisable,
				startup: []string{"-c a=1", `-c search_path=s\ t`, "-c default_transaction_read_only=on"},
			},
		},
		"socket directory": {
			cfg: config.Source{DSN: "postgres:///d?port=1"}, sockets: []string{"/tmp/.s.PGSQL.1"},
			want: options{host: "/tmp", port: 1, user: "me", database: "d", ssl: sslPrefer},
		},
		"no socket through docker": {
			cfg: config.Source{DSN: "postgres:///d", Docker: &config.Docker{}}, sockets: []string{"/tmp/.s.PGSQL.5432"},
			want: options{host: "127.0.0.1", port: 5432, user: "me", database: "d", ssl: sslPrefer},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Engine = config.Postgres
			got, err := newOptions(tc.cfg, fakeEnvironment(t.TempDir(), tc.variables, tc.sockets...), slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.startup, tc.want.startup) {
				t.Errorf("startup options %q, want %q", got.startup, tc.want.startup)
			}
			got.startup, tc.want.startup = nil, nil
			if g, w := describeOptions(got), describeOptions(tc.want); g != w {
				t.Errorf("got  %s\nwant %s", g, w)
			}
		})
	}
}

func describeOptions(o options) string {
	return strings.Join([]string{o.host, o.hostAddress, string(rune('0' + o.port)), o.user, o.password, o.database, o.application, string(rune('0' + o.ssl))}, "|")
}

func TestInvalidParameters(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	for _, query := range []string{"sslmode=x", "port=x", "hostaddr=x", "statement-cache-capacity=x"} {
		name, _, _ := strings.Cut(query, "=")
		_, err := newOptions(config.Source{Engine: config.Postgres, DSN: "postgres://u:hunter2@h?" + query}, fakeEnvironment("", nil), log)
		if name != "port" {
			sqltest.WantError(t, err, "`"+name+"`")
		}
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", query, err)
		}
	}
	if _, err := newOptions(config.Source{Engine: config.Postgres, DSN: "postgres://u:p@h?pool=hunter2"}, fakeEnvironment("", nil), log); err != nil {
		t.Error(err)
	}
	if got := logged.String(); !strings.Contains(got, "parameter=pool") || strings.Contains(got, "hunter2") {
		t.Errorf("logged %q", got)
	}
}

func TestPasswordFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	write := func(path, text string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	custom, open := filepath.Join(home, "custom"), filepath.Join(home, "open")
	write(filepath.Join(home, ".pgpass"), "# comment\nh:5432:d:u:home\\:1\n*:*:*:v:any\nlocalhost:5432:d:u:local\n", 0o600)
	write(custom, "h:5432:d:u:custom\n", 0o600)
	write(open, "*:*:*:*:open\n", 0o644)
	for _, tc := range []struct{ dsn, file, want string }{
		{"postgres://u@h/d", "", "home:1"},
		{"postgres://u@h/d", custom, "custom"},
		{"postgres://v@h/d", custom, "any"},
		{"postgres://u@h/d", open, "home:1"},
		{"postgres://u:p@h/d", custom, "p"},
		{"postgres://u@/d", "", "local"},
		{"postgres://u@other/d", filepath.Join(home, "missing"), ""},
	} {
		got, err := newOptions(config.Source{Engine: config.Postgres, DSN: tc.dsn}, fakeEnvironment(home, map[string]string{"PGPASSFILE": tc.file}), slog.New(slog.DiscardHandler))
		if err != nil || got.password != tc.want {
			t.Errorf("%s with %q = %q, %v, want %q", tc.dsn, tc.file, got.password, err, tc.want)
		}
	}
}

func TestDialsTheConfiguredName(t *testing.T) {
	t.Parallel()
	for cfg, want := range map[*config.Source]string{
		{Host: "db.internal", Port: 6000}:                             "tcp db.internal:6000",
		{DSN: "postgres://db.internal/x"}:                             "tcp db.internal:5432",
		{DSN: "postgres://u:p@[::1]:1/x?sslmode=disable"}:             "tcp [::1]:1",
		{DSN: "postgres://db.internal/x?hostaddr=10.0.0.1"}:           "tcp 10.0.0.1:5432",
		{DSN: "postgres://%2Fvar%2Frun/x?sslmode=verify-full&port=1"}: "unix /var/run/.s.PGSQL.1",
	} {
		cfg.Engine = config.Postgres
		dialer := new(sqltest.Dialer)
		s, err := New(*cfg, dialer, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		if asked := dialer.Asked(); len(asked) > 0 {
			t.Errorf("New dialed %q", asked)
		}
		sqltest.WantError(t, s.Ping(t.Context()), "connect to postgres")
		if asked := dialer.Asked(); len(asked) == 0 || slices.ContainsFunc(asked, func(a string) bool { return a != want }) {
			t.Errorf("dialed %q, want %q", asked, want)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestRefusesWritesBeforeConnecting(t *testing.T) {
	t.Parallel()
	dialer := new(sqltest.Dialer)
	s, err := New(config.Source{Engine: config.Postgres, Host: "h"}, dialer, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = sqltest.Client{Source: s}.Query(t.Context(), "DELETE FROM t", 1)
	sqltest.WantError(t, err, "use execute")
	if asked := dialer.Asked(); len(asked) > 0 {
		t.Errorf("dialed %q", asked)
	}
}

func TestConnectTimeout(t *testing.T) {
	t.Parallel()
	seconds := uint32(1)
	s, err := New(config.Source{Engine: config.Postgres, Host: "h", ConnectTimeoutSeconds: &seconds}, hangingDialer{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	started := time.Now()
	if err := s.Ping(t.Context()); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 5*time.Second {
		t.Errorf("%v after %s", err, time.Since(started))
	}
}
