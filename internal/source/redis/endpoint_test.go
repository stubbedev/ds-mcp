package redis

import (
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestNewEndpoint(t *testing.T) {
	t.Parallel()

	const awkward = "p@ss:w/rd#1?x=%41"
	tests := map[string]struct {
		cfg        config.Source
		want       endpoint
		serverName string
	}{
		"defaults":              {cfg: config.Source{}, want: endpoint{address: "127.0.0.1:6379"}},
		"fields":                {cfg: config.Source{Host: "h", Port: 7000, User: "u", Password: awkward, Database: "4"}, want: endpoint{address: "h:7000", user: "u", password: awkward, database: 4}},
		"ipv6":                  {cfg: config.Source{Host: "::1"}, want: endpoint{address: "[::1]:6379"}},
		"dsn":                   {cfg: config.Source{DSN: "redis://u:p%40ss%2F@h:7000/3"}, want: endpoint{address: "h:7000", user: "u", password: "p@ss/", database: 3}},
		"dsn ipv6":              {cfg: config.Source{DSN: "valkey://[::1]/"}, want: endpoint{address: "[::1]:6379"}},
		"dsn with a password":   {cfg: config.Source{DSN: "redis://:p@h"}, want: endpoint{address: "h:6379", password: "p"}},
		"dsn with a protocol":   {cfg: config.Source{DSN: "redis://h/2?protocol=resp3"}, want: endpoint{address: "h:6379", database: 2}},
		"fields beat the dsn":   {cfg: config.Source{DSN: "redis://u:p@h/3", Database: "0", User: "v", Password: "q"}, want: endpoint{address: "h:6379", user: "v", password: "q"}},
		"tls":                   {cfg: config.Source{DSN: "rediss://db.example.com:6380/1"}, want: endpoint{address: "db.example.com:6380", database: 1}, serverName: "db.example.com"},
		"tls under valkey name": {cfg: config.Source{DSN: "valkeys://h"}, want: endpoint{address: "h:6379"}, serverName: "h"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Engine = config.Redis
			got, err := newEndpoint(tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			serverName := ""
			if got.tls != nil {
				serverName = got.tls.ServerName
				got.tls = nil
			}
			if got != tc.want || serverName != tc.serverName {
				t.Errorf("got %+v with TLS name %q, want %+v with %q", got, serverName, tc.want, tc.serverName)
			}
		})
	}
}

func TestNewRefusesABadEndpoint(t *testing.T) {
	t.Parallel()

	const password = "hunter2"
	tests := map[string]struct {
		cfg  config.Source
		want string
	}{
		"unescaped password": {cfg: config.Source{DSN: "redis://:" + password + "/x@h"}, want: "percent-encode"},
		"unix socket":        {cfg: config.Source{DSN: "unix://:" + password + "@/run/redis.sock"}, want: `scheme "unix"`},
		"dsn database":       {cfg: config.Source{DSN: "redis://:" + password + "@h/cache"}, want: `database "cache"`},
		"database parameter": {cfg: config.Source{DSN: "redis://:" + password + "@h?db=3"}, want: "takes no parameters"},
		"tls fragment":       {cfg: config.Source{DSN: "rediss://:" + password + "@h#insecure"}, want: "takes no parameters"},
		"negative database":  {cfg: config.Source{Database: "-1"}, want: `database "-1"`},
		"huge database":      {cfg: config.Source{Database: "99999999999"}, want: `database "99999999999"`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.cfg.Engine = config.Redis
			_, err := New(tc.cfg, nil)
			if !failsWith(err, tc.want) {
				t.Fatalf("New() error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), password) {
				t.Errorf("error leaks the password: %v", err)
			}
		})
	}
}
