package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
)

const (
	maxIdleConnections = 4
	idleTimeout        = time.Minute

	maxResponseMiB   = 32
	maxResponseBytes = maxResponseMiB << 20
	maxErrorBytes    = 8 << 10
)

type Client struct {
	Transport *http.Transport
	engine    config.Engine
	dialer    dial.Dialer
}

func NewClient(cfg config.Source, dialer dial.Dialer) *Client {
	return &Client{Transport: newTransport(cfg, dialer), engine: cfg.Engine, dialer: dialer}
}

func newTransport(cfg config.Source, dialer dial.Dialer) *http.Transport {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout())
			defer cancel()
			return dialer.DialContext(ctx, network, address)
		},
		TLSHandshakeTimeout: cfg.ConnectTimeout(),
		MaxIdleConns:        maxIdleConnections,
		MaxIdleConnsPerHost: maxIdleConnections,
		IdleConnTimeout:     idleTimeout,
	}
	if cfg.SSH == nil && cfg.Docker == nil {
		transport.Proxy = http.ProxyFromEnvironment
	}
	return transport
}

func (c *Client) Close() error {
	c.Transport.CloseIdleConnections()
	if err := c.dialer.Close(); err != nil {
		return fmt.Errorf("close the %s connection: %w", c.engine, err)
	}
	return nil
}

// Send returns a response with a 2xx status, whose body the caller closes. A
// transport, unlike a client, does not follow redirects: one could turn a read
// into a write or carry the login to another host.
func (c *Client) Send(req *http.Request) (*http.Response, error) {
	resp, err := c.Transport.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("send the request to %s: %w", c.engine, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		defer resp.Body.Close()
		return nil, c.refused(resp)
	}
	return resp, nil
}

// Refusal is an answer with an error status.
type Refusal struct {
	Engine config.Engine
	Status string
	Body   string
}

func (r *Refusal) Error() string {
	status := fmt.Sprintf("%s %s", r.Engine, r.Status)
	if r.Body == "" {
		return status
	}
	return status + ": " + r.Body
}

func (c *Client) refused(resp *http.Response) error {
	if location, err := resp.Location(); err == nil && resp.StatusCode < http.StatusBadRequest {
		return fmt.Errorf("%s %s to %s, which is not followed", c.engine, resp.Status, location.Redacted())
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes+1))
	refusal := &Refusal{
		Engine: c.engine,
		Status: resp.Status,
		Body:   strings.TrimSpace(strings.ToValidUTF8(string(body[:min(len(body), maxErrorBytes)]), "")),
	}
	if len(body) > maxErrorBytes {
		refusal.Body += fmt.Sprintf(" [cut after %d bytes]", maxErrorBytes)
	}
	if err != nil {
		return fmt.Errorf("%w (read the rest of the response: %w)", refusal, err)
	}
	return refusal
}

// Capped fails when the body is over the limit on responses. The advice says
// how to ask for less.
func Capped(body io.Reader, advice string) io.Reader {
	return &cappedReader{body: body, left: maxResponseBytes, advice: advice}
}

type cappedReader struct {
	body   io.Reader
	left   int
	advice string
	over   error
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.over != nil {
		return 0, c.over
	}
	n, err := c.body.Read(p[:min(len(p), c.left+1)])
	if n > c.left {
		c.over = fmt.Errorf("the response is over the limit of %d MiB; ask for less with %s", maxResponseMiB, c.advice)
		return c.left, c.over
	}
	c.left -= n
	return n, err
}
