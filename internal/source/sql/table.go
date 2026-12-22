package sql

import (
	"fmt"
	"slices"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	MaxTables  = 1000
	MaxColumns = 500

	tablesKey       = "tables"
	tableKey        = "table"
	returnedKey     = "returned"
	rowsAffectedKey = "rows_affected"
	lastInsertIDKey = "last_insert_id"
)

// Rows is an open result. The cells of a row are only valid until Next.
type Rows interface {
	Columns() []string
	Next() bool
	WriteCells(out *result.Encoder) error
	Err() error
}

// TextRows can also tell what a cell of the current row says.
type TextRows interface {
	Rows
	Text(column int) string
}

type Written struct {
	Rows      int
	Truncated bool
}

// WriteTable reads one row past the limit to learn whether there are more. The
// caller must then stop the query instead of draining it.
func WriteTable(out *result.Encoder, rows Rows, limit int) (Written, error) {
	out.BeginTable(rows.Columns())
	var written Written
	for rows.Next() {
		if written.Rows == limit {
			written.Truncated = true
			break
		}
		out.BeginRow()
		if err := rows.WriteCells(out); err != nil {
			return written, fmt.Errorf("read row %d: %w", written.Rows+1, err)
		}
		out.EndRow()
		written.Rows++
	}
	if !written.Truncated {
		if err := rows.Err(); err != nil {
			return written, err
		}
	}
	out.EndTable(written.Truncated)
	return written, nil
}

func WriteTables(out *result.Encoder, engine config.Engine, rows Rows) (Written, error) {
	out.BeginObject()
	out.Key(config.FieldEngine)
	out.String(string(engine))
	out.Key(tablesKey)
	written, err := WriteTable(out, rows, MaxTables)
	out.EndObject()
	return written, err
}

// Description is a table whose columns are the rows of a result.
type Description struct {
	Engine config.Engine
	Table  string
	// NameColumn is the position of the cell that names the described column.
	NameColumn int
}

// Write fails when the table has no columns, because then it does not exist.
func (d Description) Write(out *result.Encoder, rows TextRows) (Written, error) {
	out.BeginObject()
	out.Key(config.FieldEngine)
	out.String(string(d.Engine))
	out.Key(tableKey)
	out.String(d.Table)
	out.Key(result.ColumnsKey)
	var described Rows = rows
	if out.Redacts() {
		described = markedRows{TextRows: rows, nameColumn: d.NameColumn}
	}
	written, err := WriteTable(out, described, MaxColumns)
	out.EndObject()
	if err == nil && written.Rows == 0 {
		err = missingTable(d.Engine, d.Table)
	}
	return written, err
}

// markedRows adds whether the values of each described column are redacted.
type markedRows struct {
	TextRows
	nameColumn int
}

func (m markedRows) Columns() []string {
	return append(slices.Clip(m.TextRows.Columns()), config.FieldPII)
}

func (m markedRows) WriteCells(out *result.Encoder) error {
	if err := m.TextRows.WriteCells(out); err != nil {
		return err
	}
	out.Bool(out.Sensitive(m.Text(m.nameColumn)))
	return nil
}

type Execution struct {
	RowsAffected int64
	LastInsertID *uint64
}

// Write writes the result of a statement that returned no rows.
func (e Execution) Write(out *result.Encoder) {
	out.BeginObject()
	e.writeMembers(out)
	out.EndObject()
}

// WriteExecution writes the result of a statement that may return rows, which
// execute writes with WriteReturned.
func WriteExecution(out *result.Encoder, execute func() (Execution, error)) error {
	out.BeginObject()
	done, err := execute()
	if err != nil {
		return err
	}
	done.writeMembers(out)
	out.EndObject()
	return nil
}

// WriteReturned reads all rows and returns their number, though it writes no
// more than limit: to stop early could undo what the statement wrote.
func WriteReturned(out *result.Encoder, rows Rows, limit int) (int, error) {
	if len(rows.Columns()) == 0 {
		return 0, nil
	}
	out.Key(returnedKey)
	written, err := WriteTable(out, rows, limit)
	if err != nil || !written.Truncated {
		return written.Rows, err
	}
	count := written.Rows + 1
	for rows.Next() {
		count++
	}
	return count, rows.Err()
}

func (e Execution) writeMembers(out *result.Encoder) {
	out.Key(rowsAffectedKey)
	out.Int(e.RowsAffected)
	if e.LastInsertID != nil {
		out.Key(lastInsertIDKey)
		out.Uint(*e.LastInsertID)
	}
}
