// Package postgres runs SQL on Postgres.
package postgres

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

var _ source.Source = (*Source)(nil)

type Source struct {
	pool   *pgxpool.Pool
	dialer dial.Dialer
	types  *typeWriters
}

func New(cfg config.Source, dialer dial.Dialer, log *slog.Logger) (*Source, error) {
	target, err := newOptions(cfg, processEnvironment(), log)
	if err != nil {
		return nil, err
	}
	poolConfig, err := target.poolConfig(dialer, cfg.ConnectTimeout())
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create the postgres pool: %w", err)
	}
	return &Source{pool: pool, dialer: dialer, types: newTypeWriters(poolConfig.ConnConfig)}, nil
}

func (s *Source) Close() error {
	s.pool.Close()
	return s.dialer.Close()
}

func (s *Source) Ping(ctx context.Context) error {
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := (statement{text: sql.PingStatement}).run(ctx, conn.Conn().PgConn()).Close(); err != nil {
		return sql.StatementError(config.Postgres, err)
	}
	return nil
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.ParseRead(config.Postgres, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	return s.stream(ctx, conn, statement{text: text}, func(rows *rows) (sql.Written, error) {
		return sql.WriteTable(out, rows, req.Limit)
	})
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	parsed, err := sql.Parse(config.Postgres, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	return sql.WriteExecution(out, func() (sql.Execution, error) {
		reader := statement{text: parsed.Text}.run(ctx, conn.Conn().PgConn())
		_, err := s.write(ctx, reader, func(rows *rows) (sql.Written, error) {
			_, err := sql.WriteReturned(out, rows, req.Limit)
			return sql.Written{}, err
		})
		tag, closeErr := reader.Close()
		if err = cmp.Or(err, closeErr); err != nil {
			return sql.Execution{}, sql.StatementError(config.Postgres, err)
		}
		return sql.Execution{RowsAffected: tag.RowsAffected()}, nil
	})
}

func (s *Source) acquire(ctx context.Context) (*pgxpool.Conn, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, sql.ConnectError(config.Postgres, err)
	}
	return conn, nil
}

// stream cancels the statement when write stops early. The driver then drops
// the connection, which is cheaper than reading the rest of a large result.
func (s *Source) stream(ctx context.Context, conn *pgxpool.Conn, query statement, write func(*rows) (sql.Written, error)) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	reader := query.run(ctx, conn.Conn().PgConn())
	written, err := s.write(ctx, reader, write)
	if written.Truncated || err != nil {
		stop()
	}
	_, closeErr := reader.Close()
	if err == nil && !written.Truncated {
		err = closeErr
	}
	if err != nil {
		return sql.StatementError(config.Postgres, err)
	}
	return nil
}

func (s *Source) write(ctx context.Context, reader *pgconn.ResultReader, write func(*rows) (sql.Written, error)) (sql.Written, error) {
	open, err := s.openRows(ctx, reader)
	if err != nil {
		return sql.Written{}, err
	}
	return write(open)
}

type statement struct {
	text       string
	parameters []string
}

// run asks for every value in text format, which exists for every type.
func (s statement) run(ctx context.Context, conn *pgconn.PgConn) *pgconn.ResultReader {
	values := make([][]byte, len(s.parameters))
	for i, parameter := range s.parameters {
		values[i] = []byte(parameter)
	}
	return conn.ExecParams(ctx, s.text, values, nil, nil, nil)
}

type rows struct {
	reader  *pgconn.ResultReader
	columns []string
	writers []typeWriter
}

func (s *Source) openRows(ctx context.Context, reader *pgconn.ResultReader) (*rows, error) {
	fields := reader.FieldDescriptions()
	r := &rows{reader: reader, columns: make([]string, len(fields)), writers: make([]typeWriter, len(fields))}
	for i, field := range fields {
		writer, err := s.types.of(ctx, field.DataTypeOID)
		if err != nil {
			return nil, err
		}
		r.columns[i], r.writers[i] = field.Name, writer
	}
	return r, nil
}

func (r *rows) Columns() []string { return r.columns }
func (r *rows) Next() bool        { return r.reader.NextRow() }

// Err reads the end of the result, which holds the error of the statement.
func (r *rows) Err() error {
	_, err := r.reader.Close()
	return err
}

func (r *rows) Text(column int) string { return string(r.reader.Values()[column]) }

func (r *rows) WriteCells(out *result.Encoder) error {
	for i, text := range r.reader.Values() {
		if text == nil {
			out.Null()
			continue
		}
		if err := r.writers[i](out, text); err != nil {
			return sql.ColumnError(r.columns[i], err)
		}
	}
	return nil
}
