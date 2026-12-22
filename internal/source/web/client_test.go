package web

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type noNetwork struct{}

func (noNetwork) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, net.ErrClosed
}
func (noNetwork) Close() error { return nil }

func TestProxyNeverBypassesTheDialer(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		cfg     config.Source
		proxied bool
	}{
		"direct": {config.Source{}, true},
		"ssh":    {config.Source{SSH: &config.SSH{}}, false},
		"docker": {config.Source{Docker: &config.Docker{}}, false},
	} {
		if got := newTransport(test.cfg, noNetwork{}).Proxy != nil; got != test.proxied {
			t.Errorf("%s uses the proxy of the environment: %v", name, got)
		}
	}
}

func TestCapped(t *testing.T) {
	t.Parallel()
	for size, fails := range map[int]bool{0: false, maxResponseBytes: false, maxResponseBytes + 1: true} {
		body := Capped(strings.NewReader(strings.Repeat("x", size)), "LIMIT")
		read, err := io.Copy(io.Discard, struct{ io.Reader }{body})
		if _, again := body.Read(make([]byte, 1)); fails && !errors.Is(again, err) {
			t.Errorf("a second read says %v", again)
		}
		if (err != nil) != fails || read != int64(min(size, maxResponseBytes)) {
			t.Errorf("%d bytes: read %d, %v", size, read, err)
		}
		if fails && !strings.Contains(err.Error(), "32 MiB; ask for less with LIMIT") {
			t.Errorf("error %q", err)
		}
	}
}

func TestEndpoint(t *testing.T) {
	t.Parallel()
	ports := Ports{HTTP: 81, HTTPS: 444}
	for _, test := range []struct {
		cfg  config.Source
		want Endpoint
	}{
		{config.Source{}, Endpoint{Origin: "http://127.0.0.1:8123"}},
		{config.Source{Host: "::1", Port: 5, User: "u", Password: "p?/&"}, Endpoint{Origin: "http://[::1]:5", User: "u", Password: "p?/&"}},
		{config.Source{DSN: "http://h"}, Endpoint{Origin: "http://h:81"}},
		{config.Source{DSN: "https://u:p%40@h/a%2Fb/?x=1&y"}, Endpoint{Origin: "https://h:444", User: "u", Password: "p@", Path: "/a%2Fb/", Query: "x=1&y"}},
		{config.Source{DSN: "https://u:p@h:80", User: "me", Password: "mine"}, Endpoint{Origin: "https://h:80", User: "me", Password: "mine"}},
	} {
		test.cfg.Engine = config.ClickHouse
		if got, err := NewEndpoint(test.cfg, ports); err != nil || got != test.want {
			t.Errorf("%+v:\n got %+v, %v\nwant %+v", test.cfg, got, err, test.want)
		}
	}
	for _, dsn := range []string{"http://u:hunter2@h:port", "clickhouse://u:hunter2@h", "http://u:hunter2@h/#f", "http://u:hunter2@h:99999"} {
		_, err := NewEndpoint(config.Source{Engine: config.ClickHouse, DSN: dsn}, ports)
		if err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "clickhouse dsn") {
			t.Errorf("%s: error %v", dsn, err)
		}
	}
}
