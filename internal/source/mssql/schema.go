package mssql

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

// The first %s is the quoted database with a dot, or nothing.
const (
	listTables = `SELECT TOP (@p1) TABLE_SCHEMA AS table_schema, TABLE_NAME AS table_name
FROM %sINFORMATION_SCHEMA.TABLES WHERE TABLE_TYPE = 'BASE TABLE' ORDER BY 1, 2`

	describeTable = `SELECT TOP (@p1) COLUMN_NAME AS column_name, DATA_TYPE AS data_type, IS_NULLABLE AS is_nullable, COLUMN_DEFAULT AS column_default
FROM %sINFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA = @p2 AND TABLE_NAME = @p3 ORDER BY ORDINAL_POSITION`

	// OBJECT_ID finds what an unqualified name means.
	findTable = `SELECT TOP (100) s.name, CAST(CASE WHEN o.object_id = OBJECT_ID(@p3) THEN 1 ELSE 0 END AS bit)
FROM %[1]ssys.objects o JOIN %[1]ssys.schemas s ON s.schema_id = o.schema_id
WHERE o.name = @p1 AND (@p2 = N'' OR s.name = @p2) AND o.type IN ('U', 'V') ORDER BY 2 DESC, 1`

	ambiguityAdvice = "write schema.table"
)

func quoteName(name string) string { return "[" + strings.ReplaceAll(name, "]", "]]") + "]" }

// catalog is a database, or the one of the connection when it has no name.
type catalog string

func (c catalog) in(statement string) string {
	prefix := ""
	if c != "" {
		prefix = quoteName(string(c)) + "."
	}
	return fmt.Sprintf(statement, prefix)
}

func (c catalog) unqualified(name string) string {
	if c == "" {
		return quoteName(name)
	}
	return quoteName(string(c)) + ".." + quoteName(name)
}

func (s *Source) Schema(ctx context.Context, database, table string, out *result.Encoder) error {
	conn, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	in := catalog(database)
	if table != "" {
		return describe(ctx, conn, in, table, out)
	}
	return read(ctx, conn, statement{in.in(listTables), []any{sql.MaxTables + 1}}, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.WriteTables(out, config.MSSQL, rows)
	})
}

func describe(ctx context.Context, conn *stdsql.Conn, in catalog, table string, out *result.Encoder) error {
	found, err := sql.Relation{Name: table}.Locate(config.MSSQL, ambiguityAdvice, func(wanted sql.Relation) (sql.Matches, error) {
		return find(ctx, conn, in, wanted)
	})
	if err != nil {
		return err
	}
	out.SetTables(found.Name)
	query := statement{in.in(describeTable), []any{sql.MaxColumns + 1, found.Schema, found.Name}}
	return read(ctx, conn, query, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.Description{Engine: config.MSSQL, Table: table}.Write(out, rows)
	})
}

func find(ctx context.Context, conn *stdsql.Conn, in catalog, wanted sql.Relation) (found sql.Matches, err error) {
	rows, err := conn.QueryContext(ctx, in.in(findTable), wanted.Name, wanted.Schema, in.unqualified(wanted.Name))
	if err != nil {
		return sql.Matches{}, fmt.Errorf("find the %s table %q: %w", config.MSSQL, wanted.Name, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var schema string
		var meant bool
		if err := rows.Scan(&schema, &meant); err != nil {
			return sql.Matches{}, sql.StatementError(config.MSSQL, err)
		}
		found.Schemas = append(found.Schemas, schema)
		found.Resolved = found.Resolved || meant
	}
	if err := rows.Err(); err != nil {
		return sql.Matches{}, sql.StatementError(config.MSSQL, err)
	}
	return found, nil
}
