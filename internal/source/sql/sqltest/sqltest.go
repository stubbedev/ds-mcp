// Package sqltest drives a SQL source in tests.
package sqltest

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const rowLimit = 1000

// Dialer records the addresses it is asked for and connects them all to Target.
type Dialer struct {
	Target func() string

	mu    sync.Mutex
	asked []string
	open  int
}

var errNoTarget = errors.New("the test dialer has no target")

func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.asked = append(d.asked, network+" "+address)
	d.mu.Unlock()
	if d.Target == nil {
		return nil, errNoTarget
	}
	conn, err := new(net.Dialer).DialContext(ctx, dial.NetworkTCP, d.Target())
	if err != nil {
		return nil, err
	}
	d.count(1)
	return &countedConn{Conn: conn, dialer: d}, nil
}

func (*Dialer) Close() error { return nil }

func (d *Dialer) Asked() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

// Open is the number of connections that are not closed.
func (d *Dialer) Open() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open
}

func (d *Dialer) count(change int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open += change
}

type countedConn struct {
	net.Conn
	dialer *Dialer
	closed sync.Once
}

func (c *countedConn) Close() error {
	c.closed.Do(func() { c.dialer.count(-1) })
	return c.Conn.Close()
}

func encode(rules *config.PIIRules, write func(*result.Encoder) error) (string, error) {
	var redactor result.Redactor
	if rules != nil {
		redactor = pii.New(*rules)
	}
	out := result.New(redactor)
	defer out.Release()
	if err := write(out); err != nil {
		return "", err
	}
	value, err := out.Finish(result.NewStore())
	return string(value), err
}

func request(sql string, limit int) (source.Request, error) {
	query, err := json.Marshal(sql)
	return source.Request{Query: query, Limit: limit}, err
}

// Client calls one source.
type Client struct {
	Source source.Source
	PII    *config.PIIRules
}

func (c Client) Query(ctx context.Context, sql string, limit int) (string, error) {
	req, err := request(sql, limit)
	if err != nil {
		return "", err
	}
	return encode(c.PII, func(out *result.Encoder) error { return c.Source.Query(ctx, req, out) })
}

func (c Client) Execute(ctx context.Context, sql string) (string, error) {
	req, err := request(sql, rowLimit)
	if err != nil {
		return "", err
	}
	return encode(c.PII, func(out *result.Encoder) error { return c.Source.Execute(ctx, req, out) })
}

func (c Client) Schema(ctx context.Context, database, table string) (string, error) {
	return encode(c.PII, func(out *result.Encoder) error { return c.Source.Schema(ctx, database, table, out) })
}

func (c Client) MustExecute(t *testing.T, statements ...string) {
	t.Helper()
	for _, sql := range statements {
		if _, err := c.Execute(t.Context(), sql); err != nil {
			t.Fatalf("%.200s: %v", sql, err)
		}
	}
}

func (c Client) WantQuery(t *testing.T, sql, want string) {
	t.Helper()
	got, err := c.Query(t.Context(), sql, rowLimit)
	if err != nil {
		t.Errorf("%.200s: %v", sql, err)
		return
	}
	if got != want {
		t.Errorf("%.200s\n got %s\nwant %s", sql, got, want)
	}
}

func (c Client) WantSchema(t *testing.T, database, table, want string) {
	t.Helper()
	got, err := c.Schema(t.Context(), database, table)
	if err != nil {
		t.Errorf("schema of %q %q: %v", database, table, err)
		return
	}
	if got != want {
		t.Errorf("schema of %q %q\n got %s\nwant %s", database, table, got, want)
	}
}

// WantError checks that err has each part in its message.
func WantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("no error, want one with %q", parts)
		return
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not mention %q", err, part)
		}
	}
}

// Golden is an expression and the value it is rendered as.
type Golden [2]string

func (c Client) WantGoldens(t *testing.T, goldens []Golden) {
	t.Helper()
	for _, golden := range goldens {
		c.WantQuery(t, "SELECT "+golden[0]+" AS v",
			`{"columns":["v"],"rows":[[`+golden[1]+`]],"row_count":1,"truncated":false}`)
	}
}
