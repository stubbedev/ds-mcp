package rest

import (
	"bytes"
	"context"
	"errors"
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
	headerAccept      = "Accept"
	headerContentType = "Content-Type"

	maxIdleConnections = 4
	idleTimeout        = time.Minute

	maxResponseMiB   = 32
	maxResponseBytes = maxResponseMiB << 20
	maxErrorBytes    = 8 << 10
)

type client struct {
	engine    config.Engine
	narrower  string
	endpoint  endpoint
	transport *http.Transport
	dialer    dial.Dialer
}

func newClient(cfg config.Source, server endpoint, dialer dial.Dialer) *client {
	return &client{
		engine:    cfg.Engine,
		narrower:  dialects[cfg.Engine].narrower,
		endpoint:  server,
		transport: newTransport(cfg, dialer),
		dialer:    dialer,
	}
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

func (c *client) close() error {
	c.transport.CloseIdleConnections()
	if err := c.dialer.Close(); err != nil {
		return fmt.Errorf("close the %s connection: %w", c.engine, err)
	}
	return nil
}

func (c *client) send(ctx context.Context, r request) (response, error) {
	req, err := http.NewRequestWithContext(ctx, r.method, c.endpoint.origin+r.target.path(c.endpoint.prefix), bytes.NewReader(r.body.content))
	if err != nil {
		return response{}, c.failed(r, err)
	}
	req.Header = c.endpoint.header.Clone()
	if r.body.content != nil {
		req.Header.Set(headerContentType, r.body.mediaType)
	}
	if r.accept != "" {
		req.Header.Set(headerAccept, r.accept)
	}
	// A transport, unlike a client, does not follow redirects: one could turn a
	// read into a write or carry the login to another host.
	resp, err := c.transport.RoundTrip(req)
	if err != nil {
		return response{}, c.failed(r, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return response{}, c.refused(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return response{}, fmt.Errorf("read the %s response to %s: %w", c.engine, r, err)
	}
	if len(body) > maxResponseBytes {
		return response{}, fmt.Errorf("the %s response is over the limit of %d MiB; ask for less with %s", c.engine, maxResponseMiB, c.narrower)
	}
	return response{engine: c.engine, mediaType: resp.Header.Get(headerContentType), body: body}, nil
}

func (c *client) failed(r request, err error) error {
	return fmt.Errorf("send %s to %s: %w", r, c.engine, err)
}

func (c *client) refused(resp *http.Response) error {
	status := fmt.Sprintf("%s %s", c.engine, resp.Status)
	if location, err := resp.Location(); err == nil && resp.StatusCode < http.StatusBadRequest {
		return fmt.Errorf("%s to %s, which is not followed", status, location.Redacted())
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes+1))
	reason := status
	if shown := strings.TrimSpace(strings.ToValidUTF8(string(body[:min(len(body), maxErrorBytes)]), "")); shown != "" {
		reason += ": " + shown
	}
	if len(body) > maxErrorBytes {
		reason += fmt.Sprintf(" [cut after %d bytes]", maxErrorBytes)
	}
	if err != nil {
		return fmt.Errorf("%s (read the rest of the response: %w)", reason, err)
	}
	return errors.New(reason)
}
