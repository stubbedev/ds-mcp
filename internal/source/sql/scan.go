package sql

import (
	"database/sql"
	"encoding/json/jsontext"
	"fmt"
	"math"

	"github.com/stubbedev/ds-mcp/internal/result"
)

// CellWriter writes one value that is not NULL, as the driver returned it.
type CellWriter func(out *result.Encoder, value any) error

// ScannedRows reads the rows of a database/sql driver without copying them.
type ScannedRows struct {
	rows    *sql.Rows
	columns []string
	writers []CellWriter
	cells   []cell
	targets []any
	err     error
}

type cell struct{ value any }

func (c *cell) Scan(value any) error {
	c.value = value
	return nil
}

// ScanRows asks choose how to write each column.
func ScanRows(rows *sql.Rows, choose func(*sql.ColumnType) CellWriter) (*ScannedRows, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, fmt.Errorf("read the columns of the result: %w", err)
	}
	s := &ScannedRows{
		rows:    rows,
		columns: make([]string, len(types)),
		writers: make([]CellWriter, len(types)),
		cells:   make([]cell, len(types)),
		targets: make([]any, len(types)),
	}
	for i, column := range types {
		s.columns[i] = column.Name()
		s.writers[i] = choose(column)
		s.targets[i] = &s.cells[i]
	}
	return s, nil
}

func (s *ScannedRows) Columns() []string { return s.columns }

// Named gives the columns other names.
func (s *ScannedRows) Named(columns []string) *ScannedRows {
	s.columns = columns
	return s
}

func (s *ScannedRows) Next() bool {
	if !s.rows.Next() {
		s.err = s.rows.Err()
		return false
	}
	s.err = s.rows.Scan(s.targets...)
	return s.err == nil
}

func (s *ScannedRows) Err() error { return s.err }

func (s *ScannedRows) Text(column int) string {
	switch value := s.cells[column].value.(type) {
	case string:
		return value
	case []byte:
		return string(value)
	default:
		return fmt.Sprint(value)
	}
}

func (s *ScannedRows) WriteCells(out *result.Encoder) error {
	for i := range s.cells {
		if s.cells[i].value == nil {
			out.Null()
			continue
		}
		if err := s.writers[i](out, s.cells[i].value); err != nil {
			return ColumnError(s.columns[i], err)
		}
	}
	return nil
}

func ColumnError(name string, err error) error { return fmt.Errorf("column %q: %w", name, err) }

// WriteValue writes a value by its Go type.
func WriteValue(out *result.Encoder, value any) error {
	switch v := value.(type) {
	case int64:
		out.Int(v)
	case uint64:
		out.Uint(v)
	case float64:
		WriteFloat(out, v)
	case float32:
		WriteFloat(out, float64(v))
	case bool:
		out.Bool(v)
	case string:
		out.String(v)
	case []byte:
		out.Bytes(v)
	default:
		return fmt.Errorf("the driver returned a value of the unexpected type %T", value)
	}
	return nil
}

func WriteFloat(out *result.Encoder, v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		out.Null()
		return
	}
	out.Float(v)
}

// WriteJSON writes a document that databases accept and JSON forbids, such as
// one with half a surrogate pair, as text.
func WriteJSON(out *result.Encoder, document []byte) {
	if err := out.JSON(jsontext.Value(document)); err != nil {
		out.Bytes(document)
	}
}
