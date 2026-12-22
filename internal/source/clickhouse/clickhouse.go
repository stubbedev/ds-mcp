// Package clickhouse runs SQL on ClickHouse over HTTP.
package clickhouse

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
	"github.com/stubbedev/ds-mcp/internal/source/web"
)

const (
	describeTable = "DESCRIBE TABLE "
	killStatement = "KILL QUERY WHERE query_id = '%s' ASYNC"

	nameColumn = 0
)

var nameEscapes = strings.NewReplacer(`\`, `\\`, "`", "\\`")

var _ source.Source = (*Source)(nil)

type Source struct {
	web      *web.Client
	server   server
	database string
	log      *slog.Logger
	kills    sync.WaitGroup
}

func New(cfg config.Source, dialer dial.Dialer, log *slog.Logger) (*Source, error) {
	target, err := newServer(cfg)
	if err != nil {
		return nil, err
	}
	return &Source{web: web.NewClient(cfg, dialer), server: target, database: cfg.Database, log: log}, nil
}

func (s *Source) Close() error {
	s.kills.Wait()
	return s.web.Close()
}

func (s *Source) Ping(ctx context.Context) error {
	resp, err := s.send(ctx, sql.PingStatement, s.server.reading("", 1))
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.ParseRead(config.ClickHouse, req.Query, out)
	if err != nil {
		return err
	}
	return s.read(ctx, text, s.server.reading(req.Database, req.Limit), func(rows *rows) (sql.Written, error) {
		return sql.WriteTable(out, rows, req.Limit)
	})
}

// Execute asks for no rows and for an answer only once the statement is done,
// so that its status is final. The server goes on when a client leaves, so a
// cancelled statement is killed.
func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	parsed, err := sql.Parse(config.ClickHouse, req.Query, out)
	if err != nil {
		return err
	}
	id := config.AppName + "-" + rand.Text()
	resp, err := s.send(ctx, parsed.Text, s.server.executing(req.Database, id))
	if err != nil {
		if ctx.Err() != nil {
			s.kills.Go(func() { s.kill(context.WithoutCancel(ctx), id) })
		}
		return err
	}
	_ = resp.Body.Close()
	sql.Execution{}.Write(out)
	return nil
}

func (s *Source) kill(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(ctx, sql.StopTimeout)
	defer cancel()
	resp, err := s.send(ctx, fmt.Sprintf(killStatement, id), carried{settings: s.server.settings})
	if err != nil {
		sql.WarnNotStopped(s.log, err)
		return
	}
	_ = resp.Body.Close()
}

func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	database = cmp.Or(database, s.database)
	if table == "" {
		return s.read(ctx, sql.ListTables, s.server.reading(database, sql.MaxTables), func(rows *rows) (sql.Written, error) {
			return sql.WriteTables(out, config.ClickHouse, rows)
		})
	}
	out.SetTables(table)
	text := describeTable + "`" + nameEscapes.Replace(table) + "`"
	return s.read(ctx, text, s.server.reading(database, sql.MaxColumns), func(rows *rows) (sql.Written, error) {
		return sql.Description{Engine: config.ClickHouse, Table: table, NameColumn: nameColumn}.Write(out, rows)
	})
}

// read leaves the rest of a truncated result unread. The server stops the
// query when the connection closes.
func (s *Source) read(ctx context.Context, text string, with carried, write func(*rows) (sql.Written, error)) error {
	resp, err := s.send(ctx, text, with)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	open, err := openRows(resp)
	if err == nil {
		_, err = write(open)
	}
	if err != nil {
		return sql.StatementError(config.ClickHouse, err)
	}
	return nil
}

func (s *Source) send(ctx context.Context, text string, with carried) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.server.address+"?"+with.settings.Encode(), strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("prepare the %s request: %w", config.ClickHouse, err)
	}
	req.Header = s.server.header.Clone()
	if with.repeatable {
		// A key without a value is not sent. It lets the transport repeat the
		// request when the server closed an idle connection.
		req.Header[headerIdempotency] = nil
	}
	resp, err := s.web.Send(req)
	if err != nil {
		return nil, unwrapRefusal(err)
	}
	return resp, nil
}
