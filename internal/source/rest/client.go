package rest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/source/web"
)

const (
	headerAccept      = "Accept"
	headerContentType = "Content-Type"
)

type client struct {
	engine   config.Engine
	narrower string
	endpoint endpoint
	web      *web.Client
}

func newClient(cfg config.Source, server endpoint, dialer dial.Dialer) *client {
	return &client{
		engine:   cfg.Engine,
		narrower: dialects[cfg.Engine].narrower,
		endpoint: server,
		web:      web.NewClient(cfg, dialer),
	}
}

func (c *client) close() error { return c.web.Close() }

func (c *client) send(ctx context.Context, r request) (response, error) {
	req, err := http.NewRequestWithContext(ctx, r.method, c.endpoint.origin+r.target.path(c.endpoint.prefix), bytes.NewReader(r.body.content))
	if err != nil {
		return response{}, fmt.Errorf("prepare %s for %s: %w", r, c.engine, err)
	}
	req.Header = c.endpoint.header.Clone()
	if r.body.content != nil {
		req.Header.Set(headerContentType, r.body.mediaType)
	}
	if r.accept != "" {
		req.Header.Set(headerAccept, r.accept)
	}
	resp, err := c.web.Send(req)
	if err != nil {
		return response{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(web.Capped(resp.Body, c.narrower))
	if err != nil {
		return response{}, fmt.Errorf("read the %s response to %s: %w", c.engine, r, err)
	}
	return response{engine: c.engine, mediaType: resp.Header.Get(headerContentType), body: body}, nil
}
