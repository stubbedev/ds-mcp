//go:build parity

package parity

import (
	"path/filepath"
	"testing"
)

func emptyDatabase(t *testing.T) string {
	t.Helper()
	return writeFile(t, filepath.Join(t.TempDir(), "test.db"), "")
}

func sqliteSource(path string) object { return object{"engine": engineSQLite, "path": path} }

func TestSQLite(t *testing.T) {
	t.Parallel()
	s := dialect{
		kind:       engineSQLite,
		connection: object{"path": emptyDatabase(t)},
		contents: `{"engine":"sqlite","tables":` +
			tabular(`["name"]`, `[["empty_one"],["people"],["types"],["written"]]`, 4, false) + `}`,
		description: `{"engine":"sqlite","table":"people","columns":` +
			tabular(`["cid","name","type","notnull","dflt_value","pk"]`,
				`[[0,"id","INT",0,null,0],[1,"email","VARCHAR(100)",0,null,0],[2,"note","VARCHAR(100)",0,null,0]]`, 3, false) + `}`,
		writeResult:  `{"rows_affected":1,"last_insert_id":1}`,
		textType:     "VARCHAR(100)",
		columnsIssue: issueEmptyColumns,
		types: []columnType{
			{name: "integer", ddl: "INTEGER", literal: "9223372036854775807", want: "9223372036854775807"},
			{name: "real", ddl: "REAL", literal: "1.5", want: "1.5"},
			{name: "infinity", ddl: "REAL", literal: "9e999", want: "null"},
			{name: "text", ddl: "TEXT", literal: "'blåbær'", want: `"blåbær"`},
			{name: "blob", ddl: "BLOB", literal: "x'ff00'", want: `"0xff00"`},
			{name: "blob_text", ddl: "BLOB", literal: "x'6869'", want: `"hi"`},
			{name: "numeric", ddl: "NUMERIC", literal: "12.5", want: "12.5"},
			{name: "decimal", ddl: "DECIMAL(10,2)", literal: "'12.50'", want: "12.5"},
			{name: "boolean", ddl: "BOOLEAN", literal: "1", want: "1"},
			{name: "datetime", ddl: "DATETIME", literal: "'2026-01-02 03:04:05'", want: `"2026-01-02 03:04:05"`},
			{name: "date", ddl: "DATE", literal: "'2026-01-02'", want: `"2026-01-02"`},
			{name: "date_epoch", ddl: "DATETIME", literal: "1767323045", want: "1767323045"},
			{name: "untyped", ddl: "", literal: "'x'", want: `"x"`},
			{name: "text_in_integer", ddl: "INTEGER", literal: "'abc'", want: `"abc"`},
		},
		reads: []exchange{
			{name: "expressions", payload: "SELECT 1 AS i, 1.5 AS f, 'x' AS t, x'ff' AS b, NULL AS n, 1 = 1 AS yes", want: tabular(`["i","f","t","b","n","yes"]`, `[[1,1.5,"x","0xff",null,1]]`, 1, false)},
			{name: "of sqlite_master", payload: "SELECT count(*) AS n FROM sqlite_master", want: cell("n", "4")},
		},
	}.run(t)
	runChecks(t, s.refuses("query refuses REPLACE", toolQuery, onSource(sourceWritable, "REPLACE INTO written VALUES (1)"), toolExecute))
}
