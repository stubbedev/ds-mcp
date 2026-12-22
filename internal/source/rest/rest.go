// Package rest passes requests through to the HTTP APIs of Elasticsearch, OpenSearch and Qdrant.
package rest

import (
	"context"
	"fmt"
	"net/http"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const detailKey = "detail"

var _ source.Source = (*Source)(nil)

type Source struct {
	engine  config.Engine
	dialect dialect
	client  *client
}

func New(cfg config.Source, dialer dial.Dialer) (*Source, error) {
	spoken, known := dialects[cfg.Engine]
	if !known {
		return nil, fmt.Errorf("%s has no REST API", cfg.Engine)
	}
	server, err := newEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	return &Source{engine: cfg.Engine, dialect: spoken, client: newClient(cfg, server, dialer)}, nil
}

func (s *Source) Close() error { return s.client.close() }

func (s *Source) Ping(ctx context.Context) error {
	_, err := s.client.send(ctx, request{method: http.MethodGet})
	return err
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	r, err := parseRequest(req.Query, s.dialect)
	if err != nil {
		return err
	}
	if !s.dialect.reads(r.method, r.target.segments) {
		return fmt.Errorf("%s is not a read; use execute", r)
	}
	return s.answer(ctx, r, out)
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	r, err := parseRequest(req.Query, s.dialect)
	if err != nil {
		return err
	}
	return s.answer(ctx, r, out)
}

func (s *Source) answer(ctx context.Context, r request, out *result.Encoder) error {
	out.SetTables(s.dialect.containers(r.target.segments)...)
	return s.pass(ctx, r, out)
}

func (s *Source) pass(ctx context.Context, r request, out *result.Encoder) error {
	if !out.Redacts() {
		answer, err := s.client.send(ctx, r)
		if err != nil {
			return err
		}
		return answer.write(out)
	}
	if err := r.target.checkNamesFields(); err != nil {
		return err
	}
	r.accept = result.MediaType
	answer, err := s.client.send(ctx, r)
	if err != nil {
		return err
	}
	if !s.dialect.returnsBareDocument(r.target.segments) {
		if err := answer.checkNamesFields(); err != nil {
			return err
		}
	}
	return answer.write(out)
}

func (s *Source) Schema(ctx context.Context, _, table string, out *result.Encoder) error {
	member, wanted := s.dialect.many, s.dialect.list
	if table != "" {
		described, err := s.dialect.describe(table)
		if err != nil {
			return err
		}
		member, wanted = detailKey, described
		out.SetTables(table)
	}
	out.BeginObject()
	out.Key(config.FieldEngine)
	out.String(string(s.engine))
	if table != "" {
		out.Key(s.dialect.one)
		out.String(table)
	}
	out.Key(member)
	if err := s.pass(ctx, request{method: http.MethodGet, target: wanted}, out); err != nil {
		return err
	}
	out.EndObject()
	return nil
}
