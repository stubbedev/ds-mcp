// Package sqlite runs SQL on SQLite files.
package sqlite

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	driver "modernc.org/sqlite"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

// sqlite_schema has no index, but holds one row per object of the file.
const (
	listTables    = "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name LIMIT ?"
	describeTable = `SELECT cid, name, type, "notnull", dflt_value, pk FROM pragma_table_info(?) LIMIT ?`
	changedRows   = "SELECT total_changes()"

	nameColumnPosition = 1

	formatDateTime = "2006-01-02 15:04:05.999999999"
	formatOffset   = "-07:00"
	hoursPerDay    = 24
)

var _ source.Source = (*Source)(nil)

type Source struct {
	file   string
	db     *stdsql.DB
	dialer dial.Dialer
}

func New(cfg config.Source, dialer dial.Dialer) (*Source, error) {
	o, err := newOptions(cfg)
	if err != nil {
		return nil, err
	}
	connector, err := driver.NewConnector(o.uri())
	if err != nil {
		return nil, fmt.Errorf("prepare the sqlite database %q: %w", o.file, err)
	}
	return &Source{file: o.file, db: sql.OpenPool(connector), dialer: dialer}, nil
}

func (s *Source) Close() error { return errors.Join(s.db.Close(), s.dialer.Close()) }

func (s *Source) Ping(ctx context.Context) error {
	conn, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, sql.PingStatement); err != nil {
		return sql.StatementError(config.SQLite, err)
	}
	return nil
}

func (s *Source) open(ctx context.Context) (*stdsql.Conn, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("open the sqlite database %q: %w", s.file, err)
	}
	return conn, nil
}

func (s *Source) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	text, err := sql.ParseRead(config.SQLite, req.Query, out)
	if err != nil {
		return err
	}
	return s.read(ctx, statement{text: text}, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.WriteTable(out, rows, req.Limit)
	})
}

func (s *Source) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	parsed, err := sql.Parse(config.SQLite, req.Query, out)
	if err != nil {
		return err
	}
	conn, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return sql.WriteExecution(out, func() (sql.Execution, error) {
		done, err := execute(ctx, conn, parsed.Text, func(rows *sql.ScannedRows) error {
			_, err := sql.WriteReturned(out, rows, req.Limit)
			return err
		})
		if err != nil {
			return sql.Execution{}, sql.StatementError(config.SQLite, err)
		}
		return done, nil
	})
}

func execute(ctx context.Context, conn *stdsql.Conn, text string, write func(*sql.ScannedRows) error) (sql.Execution, error) {
	var before, after int64
	if err := conn.QueryRowContext(ctx, changedRows).Scan(&before); err != nil {
		return sql.Execution{}, err
	}
	if err := run(ctx, conn, text, write); err != nil {
		return sql.Execution{}, err
	}
	var affected, inserted int64
	err := conn.QueryRowContext(ctx, "SELECT changes(), last_insert_rowid(), total_changes()").Scan(&affected, &inserted, &after)
	if err != nil {
		return sql.Execution{}, err
	}
	// SQLite still reports the last INSERT after a statement that changed nothing.
	if before == after {
		affected = 0
	}
	done := sql.Execution{RowsAffected: affected}
	if inserted >= 0 {
		id := uint64(inserted)
		done.LastInsertID = &id
	}
	return done, nil
}

func run(ctx context.Context, conn *stdsql.Conn, text string, write func(*sql.ScannedRows) error) (err error) {
	rows, err := conn.QueryContext(ctx, text)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	scanned, err := sql.ScanRows(rows, returnedWriter)
	if err != nil {
		return err
	}
	return write(scanned)
}

// returnedWriter writes the times that the driver makes of the text in a date
// column, in the format of SQLite itself. A read avoids them by asking again,
// which would repeat a write.
func returnedWriter(column *stdsql.ColumnType) sql.CellWriter {
	isDate := column.DatabaseTypeName() == sql.TypeDate
	return func(out *result.Encoder, value any) error {
		t, ok := value.(time.Time)
		if !ok {
			return sql.WriteValue(out, value)
		}
		format := formatDateTime
		if isDate && t.Equal(t.Truncate(hoursPerDay*time.Hour)) {
			format = time.DateOnly
		} else if t.Location() != time.UTC {
			format += formatOffset
		}
		out.String(t.Format(format))
		return nil
	}
}

func (s *Source) Schema(ctx context.Context, _, table string, out *result.Encoder) error {
	if table == "" {
		return s.read(ctx, statement{listTables, []any{sql.MaxTables + 1}}, func(rows *sql.ScannedRows) (sql.Written, error) {
			return sql.WriteTables(out, config.SQLite, rows)
		})
	}
	out.SetTables(table)
	return s.read(ctx, statement{describeTable, []any{table, sql.MaxColumns + 1}}, func(rows *sql.ScannedRows) (sql.Written, error) {
		return sql.Description{Engine: config.SQLite, Table: table, NameColumn: nameColumnPosition}.Write(out, rows)
	})
}

type statement struct {
	text       string
	parameters []any
}

func (s *Source) read(ctx context.Context, query statement, write func(*sql.ScannedRows) (sql.Written, error)) error {
	conn, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	rows, err := conn.QueryContext(ctx, query.text, query.parameters...)
	if err != nil {
		return sql.StatementError(config.SQLite, err)
	}
	if err := readRows(ctx, conn, query.text, rows, write); err != nil {
		return sql.StatementError(config.SQLite, err)
	}
	return nil
}

func readRows(ctx context.Context, conn *stdsql.Conn, text string, rows *stdsql.Rows, write func(*sql.ScannedRows) (sql.Written, error)) (err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	scanned, err := sql.ScanRows(rows, writerOf)
	if err != nil {
		return err
	}
	undated, found, err := undatedColumns(rows)
	if err != nil {
		return err
	}
	if !found {
		_, err = write(scanned)
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	raw, err := queryUndated(ctx, conn, text, undated)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, raw.Close()) }()
	rescanned, err := sql.ScanRows(raw, writerOf)
	if err != nil {
		return err
	}
	_, err = write(rescanned.Named(scanned.Columns()))
	return err
}

func writerOf(*stdsql.ColumnType) sql.CellWriter { return sql.WriteValue }

const (
	columnAlias   = "c%d"
	statementEnd  = ";"
	selectUndated = "WITH r(%s) AS (\n%s\n) SELECT %s FROM r"
	listSeparator = ", "
)

// undatedColumns names the columns of a result, with a unary plus where the
// driver would turn the text of a date column into a time and lose its format.
// The plus changes no value, but its result has no declared type.
func undatedColumns(rows *stdsql.Rows) (selected []string, dated bool, err error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, false, err
	}
	for i, column := range types {
		name := fmt.Sprintf(columnAlias, i)
		switch column.DatabaseTypeName() {
		case sql.TypeDate, sql.TypeDateTime, sql.TypeTimestamp:
			name = "+" + name
			dated = true
		}
		selected = append(selected, name)
	}
	return selected, dated, nil
}

// queryUndated tries the text up to each semicolon from the last one, because
// the statement must lose the one that ends it to become part of another.
func queryUndated(ctx context.Context, conn *stdsql.Conn, text string, selected []string) (*stdsql.Rows, error) {
	names := make([]string, len(selected))
	for i := range selected {
		names[i] = fmt.Sprintf(columnAlias, i)
	}
	for {
		rows, err := conn.QueryContext(ctx, fmt.Sprintf(selectUndated, strings.Join(names, listSeparator), text, strings.Join(selected, listSeparator)))
		if err == nil {
			return rows, nil
		}
		shorter, _, ok := strings.CutLast(text, statementEnd)
		if !ok || ctx.Err() != nil {
			return nil, err
		}
		text = shorter
	}
}
