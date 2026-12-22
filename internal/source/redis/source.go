// Package redis reads and writes Redis and Valkey.
package redis

import (
	"context"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9/logging"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	memberResult   = "result"
	memberKeyspace = "keyspace"
	memberKey      = "key"
	memberType     = "type"
	memberTTL      = "ttl"
)

var _ source.Source = (*Source)(nil)

type Source struct {
	engine   config.Engine
	pool     *pool
	database int
	mode     config.PIIMode
}

func New(cfg config.Source, dialer dial.Dialer) (*Source, error) {
	target, err := newEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	logging.Disable()
	s := &Source{
		engine:   cfg.Engine,
		pool:     newPool(target, dialer, cfg.ConnectTimeout()),
		database: target.database,
	}
	if cfg.PII != nil {
		s.mode = cfg.PII.Mode
	}
	return s, nil
}

func (s *Source) Close() error { return s.pool.close() }

func (s *Source) Ping(ctx context.Context) error {
	_, err := s.run(ctx, "", command{ping})
	return err
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	cmd, err := parseCommand(req.Query)
	if err != nil {
		return err
	}
	if err := cmd.checkRead(); err != nil {
		return err
	}
	return s.answer(ctx, req.Database, cmd, out)
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	cmd, err := parseCommand(req.Query)
	if err != nil {
		return err
	}
	return s.answer(ctx, req.Database, cmd, out)
}

func (s *Source) answer(ctx context.Context, database string, cmd command, out *result.Encoder) error {
	sent, write := cmd, cmd.layout()
	if out.Redacts() {
		sent, write = cmd.namingFields(), cmd.redactedLayout()
	}
	reply, err := s.run(ctx, database, sent)
	if err != nil {
		return err
	}
	out.BeginObject()
	out.Key(memberResult)
	if err := write(s.writer(reply, out)); err != nil {
		return cmd.unreadable(err)
	}
	out.EndObject()
	return nil
}

type property struct {
	name string
	cmd  command
}

func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	properties := []property{{memberKeyspace, command{info, memberKeyspace}}}
	if table != "" {
		properties = []property{{memberType, command{typeOf, table}}, {memberTTL, command{ttl, table}}}
		out.SetTables(table)
	}
	out.BeginObject()
	out.Key(config.FieldEngine)
	out.String(string(s.engine))
	if table != "" {
		out.Key(memberKey)
		out.String(table)
	}
	for _, p := range properties {
		reply, err := s.run(ctx, database, p.cmd)
		if err != nil {
			return err
		}
		out.Key(p.name)
		if err := s.writer(reply, out).value(); err != nil {
			return p.cmd.unreadable(err)
		}
	}
	out.EndObject()
	return nil
}

func (s *Source) writer(reply cursor, out *result.Encoder) *writer {
	return &writer{cursor: reply, out: out, mode: s.mode}
}

func (s *Source) run(ctx context.Context, database string, cmd command) (cursor, error) {
	index := s.database
	if database != "" {
		var err error
		if index, err = parseDatabase(database); err != nil {
			return cursor{}, err
		}
	}
	var reply replyBuffer
	if err := s.pool.run(ctx, index, cmd, &reply); err != nil {
		return cursor{}, err
	}
	answer := cursor{rest: reply.data}
	first, err := answer.peek()
	if err != nil {
		return cursor{}, cmd.unreadable(err)
	}
	if first.isError() {
		return cursor{}, fmt.Errorf("%s: %w", cmd[0], errors.New(string(first.text)))
	}
	return answer, nil
}
