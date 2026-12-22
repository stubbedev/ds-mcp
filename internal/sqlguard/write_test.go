package sqlguard

import (
	"slices"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestRunnable(t *testing.T) {
	t.Parallel()
	for sql, runs := range map[string]bool{
		"COPY t FROM STDIN":                            false,
		"copy s.t (a, b) from stdin with (format csv)": false,
		"/* load */ COPY BINARY t FROM STDIN;":         false,
		"COPY t TO STDOUT":                             false,
		"COPY (SELECT * FROM stdin) TO STDOUT":         false,
		"COPY (SELECT * FROM stdin) TO '/tmp/x'":       true,
		`COPY "stdin" FROM '/tmp/x'`:                   true,
		"COPY t FROM PROGRAM 'cat'":                    true,
		"INSERT INTO t SELECT * FROM stdin":            true,
		"INSERT INTO t VALUES ('COPY t FROM STDIN')":   true,
		"": true,
	} {
		if err := Inspect(config.Postgres, sql).Runnable(); (err == nil) != runs {
			t.Errorf("%s: %v", sql, err)
		}
	}
	if err := Inspect(config.MySQL, "COPY t FROM STDIN").Runnable(); err != nil {
		t.Errorf("mysql leaves its syntax to the server: %v", err)
	}
}

func TestReturnsRows(t *testing.T) {
	t.Parallel()
	for sql, returns := range map[string]bool{
		"SELECT 1":                             true,
		"(SELECT 1)":                           true,
		"WITH x AS (SELECT 1) DELETE FROM t":   true,
		"CALL p()":                             true,
		"ANALYZE TABLE t":                      true,
		"DELETE FROM t RETURNING id":           true,
		"INSERT INTO t VALUES (1) returning *": true,
		"INSERT INTO t VALUES ('RETURNING')":   false,
		"INSERT INTO t SELECT * FROM u":        false,
		"UPDATE t SET a = 1":                   false,
		"CREATE TABLE t (a INT)":               false,
		"":                                     false,
	} {
		if got := Inspect(config.MariaDB, sql).ReturnsRows(); got != returns {
			t.Errorf("%s: %t", sql, got)
		}
	}
}

func TestPossibleTables(t *testing.T) {
	t.Parallel()
	for sql, table := range map[string]string{
		"INSERT INTO app.users VALUES (1) RETURNING *":                                  "users",
		`MERGE INTO "Users" u USING x ON true WHEN MATCHED THEN DO NOTHING RETURNING *`: "Users",
		`UPDATE WAT "a b" RETURNING *`:                                                  "a b",
		"DELETE FROM users WHERE a = 'x' RETURNING § 'unterminated":                     "users",
	} {
		if got := Inspect(config.Postgres, sql).PossibleTables(); !slices.Contains(got, table) {
			t.Errorf("%s: %q lacks %q", sql, got, table)
		}
	}
	if got := Inspect(config.Postgres, "SELECT note FROM a").PossibleTables(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("a read has the tables %q", got)
	}
}
