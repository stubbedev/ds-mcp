package mongo

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const awkwardPassword = `p@:/%?#[]&= "å`

var errUnreachable = errors.New("unreachable")

type fakeDialer struct {
	dialed chan string
	closed int
}

func newFakeDialer() *fakeDialer { return &fakeDialer{dialed: make(chan string, 100)} }

func (d *fakeDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	d.dialed <- address
	return nil, errUnreachable
}

func (d *fakeDialer) Close() error {
	d.closed++
	return nil
}

func TestClientOptions(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		cfg    config.Source
		hosts  []string
		direct bool
	}{
		"defaults":           {config.Source{}, []string{"127.0.0.1:27017"}, false},
		"host and port":      {config.Source{Host: "db", Port: 27018}, []string{"db:27018"}, false},
		"ipv6 host":          {config.Source{Host: "::1"}, []string{"[::1]:27017"}, false},
		"dsn":                {config.Source{DSN: "mongodb://a:1,b:2/x?replicaSet=r"}, []string{"a:1", "b:2"}, false},
		"dsn over ssh":       {config.Source{DSN: "mongodb://a:1,b:2/x?replicaSet=r", SSH: &config.SSH{}}, []string{"a:1"}, true},
		"dsn in a container": {config.Source{DSN: "mongodb://a:1,b:2", Docker: &config.Docker{}}, []string{"a:1"}, true},
		"host over ssh":      {config.Source{Host: "db", SSH: &config.SSH{}}, []string{"db:27017"}, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Engine = config.MongoDB
			opts := clientOptions(tc.cfg, newFakeDialer())
			if err := opts.Validate(); err != nil {
				t.Fatal(err)
			}
			if direct := opts.Direct != nil && *opts.Direct; !slices.Equal(opts.Hosts, tc.hosts) || direct != tc.direct {
				t.Errorf("hosts = %q, direct = %v; want %q, %v", opts.Hosts, direct, tc.hosts, tc.direct)
			}
			if *opts.ConnectTimeout != tc.cfg.ConnectTimeout() || *opts.ServerSelectionTimeout != tc.cfg.ConnectTimeout() {
				t.Errorf("timeouts = %v, %v; want %v", *opts.ConnectTimeout, *opts.ServerSelectionTimeout, tc.cfg.ConnectTimeout())
			}
		})
	}
}

func TestCredentialsAreNotParsed(t *testing.T) {
	t.Parallel()
	opts := clientOptions(config.Source{Engine: config.MongoDB, User: "a@b", Password: awkwardPassword, Database: "app"}, newFakeDialer())
	if err := opts.Validate(); err != nil {
		t.Fatal(err)
	}
	if opts.Auth.Username != "a@b" || opts.Auth.Password != awkwardPassword || opts.Auth.AuthSource != "app" {
		t.Errorf("credentials = %+v", opts.Auth)
	}
}

func TestDSNOptionsWinOverTheDefaults(t *testing.T) {
	t.Parallel()
	opts := clientOptions(config.Source{DSN: "mongodb://db/?maxPoolSize=9&heartbeatFrequencyMS=2000"}, newFakeDialer())
	if *opts.MaxPoolSize != 9 || *opts.HeartbeatInterval != 2*time.Second {
		t.Errorf("pool = %d, heartbeat = %v", *opts.MaxPoolSize, *opts.HeartbeatInterval)
	}
}

func TestDefaultDatabase(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		cfg  config.Source
		want string
	}{
		"default_database": {config.Source{DefaultDatabase: "a", Database: "b", DSN: "mongodb://h/c"}, "a"},
		"database":         {config.Source{Database: "b", DSN: "mongodb://h/c"}, "b"},
		"dsn":              {config.Source{DSN: "mongodb://u:p%2F@h1,h2:1/c%20d?authSource=admin"}, "c d"},
		"srv dsn":          {config.Source{DSN: "mongodb+srv://u:p@h.example.com/c"}, "c"},
		"slash in options": {config.Source{DSN: "mongodb://h?tlsCAFile=/etc/ca"}, ""},
		"none":             {config.Source{DSN: "mongodb://h"}, ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := defaultDatabase(tc.cfg)
			if err != nil || got != tc.want {
				t.Errorf("defaultDatabase() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRefusedBeforeConnecting(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		cfg   config.Source
		query string
		want  string
	}{
		"write":            {config.Source{Database: "d"}, `{"insert":"t","documents":[{}]}`, "use execute"},
		"aggregate writes": {config.Source{Database: "d"}, `{"aggregate":"t","pipeline":[{"$out":"x"}]}`, "use execute"},
		"no document":      {config.Source{Database: "d"}, `[]`, "command document"},
		"no database":      {config.Source{}, `{"find":"t"}`, "no database given"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dialer := newFakeDialer()
			src, err := New(tc.cfg, dialer)
			if err != nil {
				t.Fatal(err)
			}
			out := result.New(nil)
			defer out.Release()
			err = src.Query(t.Context(), source.Request{Query: []byte(tc.query), Limit: 1}, out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if err := src.Close(); err != nil || dialer.closed != 1 || len(dialer.dialed) != 0 {
				t.Errorf("close = %v, dialer closed %d times, dialed %d times", err, dialer.closed, len(dialer.dialed))
			}
		})
	}
}

func TestUnreachableServer(t *testing.T) {
	t.Parallel()
	timeout := uint32(1)
	dialer := newFakeDialer()
	src, err := New(config.Source{
		Engine: config.MongoDB, Host: "db.internal", User: "u", Password: awkwardPassword, ConnectTimeoutSeconds: &timeout,
	}, dialer)
	if err != nil {
		t.Fatal(err)
	}
	err = src.Ping(t.Context())
	if err == nil || !strings.Contains(err.Error(), errUnreachable.Error()) || strings.Contains(err.Error(), awkwardPassword) {
		t.Errorf("error = %v", err)
	}
	if address := <-dialer.dialed; address != "db.internal:27017" {
		t.Errorf("dialed %q", address)
	}
	if err := src.Close(); err != nil || dialer.closed != 1 {
		t.Errorf("close = %v, dialer closed %d times", err, dialer.closed)
	}
}

func TestInvalidDSNsDoNotLeakCredentials(t *testing.T) {
	t.Parallel()
	const secret = "hunter2"
	for _, dsn := range []string{
		"mongodb://u:" + secret + "@h:port/d",
		"mongodb://u:" + secret + "%zz@h/d",
		"mongodb://u:" + secret + "/x@h/d%zz",
		"mongodb://u:" + secret + "@h/d%zz",
		"postgres://u:" + secret + "@h/d",
		"mongodb+srv://u:" + secret + "@h:1/d",
	} {
		t.Run(dsn, func(t *testing.T) {
			t.Parallel()
			src, err := New(config.Source{Engine: config.MongoDB, DSN: dsn}, newFakeDialer())
			if err == nil {
				defer src.Close()
				err = src.Ping(t.Context())
			}
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Errorf("error = %v", err)
			}
		})
	}
}

func TestCancelledContextDoesNotConnect(t *testing.T) {
	t.Parallel()
	src, err := New(config.Source{Engine: config.MongoDB}, newFakeDialer())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := src.Ping(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want %v", err, context.Canceled)
	}
}
