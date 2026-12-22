//go:build parity

package parity

import (
	"fmt"
	"strings"
	"testing"
)

const (
	issueErrorPII     = 32
	issuePostgresType = 37
	issueEmptyColumns = 40
	issueClickHouse   = 41
)

// columnType is one column of the types table: how it is declared, filled and rendered.
type columnType struct {
	name    string
	ddl     string
	literal string
	want    string
	issue   int
}

type dialect struct {
	kind         string
	connection   object
	container    string
	viaDocker    object
	prepare      []string
	tableSuffix  string
	textType     string
	contents     string
	description  string
	writeResult  string
	types        []columnType
	reads        []exchange
	columnsIssue int
}

func tabular(columns, rows string, count int, truncated bool) string {
	return fmt.Sprintf(`{"columns":%s,"rows":%s,"row_count":%d,"truncated":%t}`, columns, rows, count, truncated)
}

func cell(column, value string) string {
	return tabular(fmt.Sprintf("[%q]", column), "[["+value+"]]", 1, false)
}

const (
	// singleTenth is 0.1 stored in 32 bits and widened to 64.
	singleTenth = "0.10000000149011612"

	selectPeople  = "SELECT id, email, note FROM people ORDER BY id"
	peopleColumns = `["id","email","note"]`

	noteWithPII = "call +45 12 34 56 78 or z@y.co"
)

func (d dialect) engine() engine {
	columns, literals, nulls := []string{"row_id INT"}, []string{"1"}, []string{"2"}
	var names []string
	reads := d.reads
	for _, c := range d.types {
		column := "c_" + c.name
		names = append(names, column)
		columns = append(columns, column+" "+c.ddl)
		literals = append(literals, c.literal)
		nulls = append(nulls, "NULL")
		reads = append(reads, exchange{
			name:    "type " + c.name,
			payload: fmt.Sprintf("SELECT %s FROM types WHERE row_id = 1", column),
			want:    cell(column, c.want),
			issue:   c.issue,
		})
	}
	reads = append(reads, exchange{
		name:    "NULL of every type",
		payload: fmt.Sprintf("SELECT %s FROM types WHERE row_id = 2", strings.Join(names, ", ")),
		want: tabular(
			`["`+strings.Join(names, `","`)+`"]`,
			"[["+strings.TrimSuffix(strings.Repeat("null,", len(names)), ",")+"]]", 1, false,
		),
	})

	create := func(table, columns string) any {
		return fmt.Sprintf("CREATE TABLE %s (%s)%s", table, columns, d.tableSuffix)
	}
	var setup []any
	for _, statement := range d.prepare {
		setup = append(setup, statement)
	}
	setup = append(
		setup,
		create("people", "id INT, email "+d.textType+", note "+d.textType),
		"INSERT INTO people VALUES (1, 'a@b.co', 'hi'), (2, NULL, '"+noteWithPII+"')",
		create("written", "id INT"),
		create("empty_one", "id INT, name VARCHAR(10)"),
		create("types", strings.Join(columns, ", ")),
		"INSERT INTO types VALUES ("+strings.Join(literals, ", ")+")",
		"INSERT INTO types VALUES ("+strings.Join(nulls, ", ")+")",
	)

	countWritten := "SELECT COUNT(*) AS n FROM written"
	return engine{
		kind:        d.kind,
		connection:  d.connection,
		container:   d.container,
		viaDocker:   d.viaDocker,
		setup:       setup,
		contents:    d.contents,
		table:       "people",
		description: d.description,
		read: exchange{
			payload: selectPeople,
			want:    tabular(peopleColumns, `[[1,"a@b.co","hi"],[2,null,"`+noteWithPII+`"]]`, 2, false),
		},
		limited: &exchange{
			payload: selectPeople,
			want:    tabular(peopleColumns, `[[1,"a@b.co","hi"]]`, 1, true),
		},
		reads:       reads,
		write:       "INSERT INTO written VALUES (7)",
		writeResult: d.writeResult,
		written:     countWritten,
		before:      cell("n", "0"),
		after:       cell("n", "1"),
		sensitive:   selectPeople,
		redacted:    tabular(peopleColumns, `[[1,"[redacted]","hi"],[2,null,"call [redacted] or [redacted]"]]`, 2, false),
		hashed:      tabular(peopleColumns, `[[1,"`+hashedEmail+`","hi"],[2,null,"call `+hashedPhone+` or `+hashedOther+`"]]`, 2, false),
		absent:      tabular(`["id","note"]`, `[[1,"hi"],[2,"call [redacted] or [redacted]"]]`, 2, false),
	}
}

func (d dialect) run(t *testing.T) *session {
	t.Helper()
	s := d.engine().run(t)
	runChecks(
		t,
		s.expects("query of an empty table keeps its columns", toolQuery, onSource(sourceWritable, "SELECT id, name FROM empty_one"),
			tabular(`["id","name"]`, "[]", 0, false)).forIssue(d.columnsIssue),
		s.expects("query with a trailing semicolon", toolQuery, onSource(sourceWritable, "SELECT 1 AS one;"), cell("one", "1")),
		s.expects("query with limit 0", toolQuery, with(onSource(sourceWritable, selectPeople), "limit", 0), tabular(peopleColumns, "[]", 0, true)),
		s.expects("query of a common table expression", toolQuery, onSource(sourceWritable, "WITH x AS (SELECT 1 AS one) SELECT one FROM x"), cell("one", "1")),
		s.refuses("query of a missing table", toolQuery, onSource(sourceWritable, "SELECT * FROM missing_table"), "missing_table"),
		s.refuses("query of two statements", toolQuery, onSource(sourceWritable, "SELECT 1; SELECT 2")),
		s.refuses("query payload that is not a string", toolQuery, onSource(sourceWritable, object{"find": "people"})),
		s.refuses("execute with a syntax error", toolExecute, onSource(sourceWritable, "CREATE TABEL x (id INT)")),
		check{name: "schema marks pii columns", run: func() error { return describesPII(s) }},
	)
	return s
}

// describesPII wants the described columns to end in a pii flag that is set for email only.
func describesPII(s *session) error {
	text, err := s.succeed(toolSchema, object{"source": sourceRedact, "table": "people"})
	if err != nil {
		return err
	}
	decoded, err := decode(text)
	if err != nil {
		return err
	}
	described, ok := decoded.(object)["columns"].(object)
	if !ok {
		return mismatchf("no described columns in %s", text)
	}
	headers, ok := described["columns"].([]any)
	if !ok || len(headers) == 0 || headers[len(headers)-1] != "pii" {
		return mismatchf("the last described column is not pii: %s", text)
	}
	rows, ok := described["rows"].([]any)
	if !ok || len(rows) != 3 {
		return mismatchf("want three described columns: %s", text)
	}
	for i, row := range rows {
		cells, ok := row.([]any)
		if !ok || len(cells) != len(headers) || cells[len(cells)-1] != (i == 1) {
			return mismatchf("row %d should have pii = %t: %s", i, i == 1, text)
		}
	}
	return nil
}
