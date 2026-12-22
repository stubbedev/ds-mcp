package postgres

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	listTables = `SELECT table_schema, table_name FROM information_schema.tables
WHERE table_type = 'BASE TABLE' AND table_schema NOT IN ('pg_catalog', 'information_schema')
ORDER BY 1, 2 LIMIT $1`

	listTablesOfSchema = `SELECT table_schema, table_name FROM information_schema.tables
WHERE table_type = 'BASE TABLE' AND table_schema = $2
ORDER BY 1, 2 LIMIT $1`

	describeTable = `SELECT column_name, data_type, is_nullable, column_default FROM information_schema.columns
WHERE table_schema = $1 AND table_name = $2
ORDER BY ordinal_position LIMIT $3`

	// Served by pg_class_relname_nsp_index. The first row is the table an
	// unqualified name means, if it means any.
	findTable = `SELECT n.nspname, c.oid IS NOT DISTINCT FROM pg_catalog.to_regclass(pg_catalog.quote_ident($1::text))
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = $1::text::name AND c.relkind IN ('r', 'v', 'f', 'p')
ORDER BY 2 DESC, 1 LIMIT 100`

	findTableInSchema = `SELECT n.nspname, true
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = $1::text::name AND n.nspname = $2::text::name AND c.relkind IN ('r', 'v', 'f', 'p') LIMIT 1`

	ambiguityAdvice = "name one as `" + config.FieldDatabase + "`, or write schema.table"
)

func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if table != "" {
		return s.describe(ctx, conn, sql.Relation{Schema: database, Name: table}, out)
	}
	query := statement{text: listTables, parameters: []string{pastLimit(sql.MaxTables)}}
	if database != "" {
		query = statement{text: listTablesOfSchema, parameters: append(query.parameters, database)}
	}
	return s.stream(ctx, conn, query, func(rows *rows) (sql.Written, error) {
		return sql.WriteTables(out, config.Postgres, rows)
	})
}

// pastLimit has one row to spare, which tells that the result is truncated.
func pastLimit(limit int) string { return strconv.Itoa(limit + 1) }

func (s *Source) describe(ctx context.Context, conn *pgxpool.Conn, wanted sql.Relation, out *result.Encoder) error {
	found, err := wanted.Locate(config.Postgres, ambiguityAdvice, func(r sql.Relation) (sql.Matches, error) {
		return find(ctx, conn, r)
	})
	if err != nil {
		return err
	}
	out.SetTables(found.Name)
	query := statement{text: describeTable, parameters: []string{found.Schema, found.Name, pastLimit(sql.MaxColumns)}}
	return s.stream(ctx, conn, query, func(rows *rows) (sql.Written, error) {
		return sql.Description{Engine: config.Postgres, Table: wanted.Name}.Write(out, rows)
	})
}

func find(ctx context.Context, conn *pgxpool.Conn, wanted sql.Relation) (sql.Matches, error) {
	query := statement{text: findTable, parameters: []string{wanted.Name}}
	if wanted.Schema != "" {
		query = statement{text: findTableInSchema, parameters: []string{wanted.Name, wanted.Schema}}
	}
	read := query.run(ctx, conn.Conn().PgConn()).Read()
	if read.Err != nil {
		return sql.Matches{}, fmt.Errorf("find the postgres table %q: %w", wanted.Name, read.Err)
	}
	var found sql.Matches
	for i, row := range read.Rows {
		found.Schemas = append(found.Schemas, string(row[0]))
		found.Resolved = found.Resolved || i == 0 && row[1][0] == truth
	}
	return found, nil
}
