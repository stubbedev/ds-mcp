// Package sql holds what the SQL engines have in common.
package sql

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/sqlguard"
)

const (
	PingStatement = "SELECT 1"
	ListTables    = "SHOW TABLES"
)

// ParseRead returns the text of a statement that only reads.
func ParseRead(engine config.Engine, query jsontext.Value, out *result.Encoder) (string, error) {
	text, report, err := inspect(engine, query)
	if err != nil {
		return "", err
	}
	if err := report.ReadOnly(); err != nil {
		return "", err
	}
	out.SetTables(report.Tables()...)
	return text, nil
}

type Statement struct {
	Text string
	// ReturnsRows tells whether it may answer with rows.
	ReturnsRows bool
}

// Parse accepts any statement that can run in one tool call.
func Parse(engine config.Engine, query jsontext.Value, out *result.Encoder) (Statement, error) {
	text, report, err := inspect(engine, query)
	if err != nil {
		return Statement{}, err
	}
	if err := report.Runnable(); err != nil {
		return Statement{}, err
	}
	if out.Redacts() {
		out.SetTables(report.PossibleTables()...)
	}
	return Statement{Text: text, ReturnsRows: report.ReturnsRows()}, nil
}

func inspect(engine config.Engine, query jsontext.Value) (string, sqlguard.Report, error) {
	if query.Kind() != jsontext.KindString {
		return "", sqlguard.Report{}, fmt.Errorf("%s is a SQL source; `query` must be a SQL statement string", engine)
	}
	var text string
	if err := json.Unmarshal(query, &text); err != nil {
		return "", sqlguard.Report{}, fmt.Errorf("read the SQL statement: %w", err)
	}
	return text, sqlguard.Inspect(engine, text), nil
}
