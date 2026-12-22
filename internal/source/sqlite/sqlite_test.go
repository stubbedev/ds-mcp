package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func open(t *testing.T, cfg config.Source) sqltest.Client {
	t.Helper()
	cfg.Engine = config.SQLite
	s, err := New(cfg, new(sqltest.Dialer))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return sqltest.Client{Source: s, PII: cfg.PII}
}

func create(t *testing.T, statements ...string) (sqltest.Client, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a b?#%41.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, config.Source{Path: path})
	db.MustExecute(t, statements...)
	return db, path
}

func table(columns, rows string, count string) string {
	return `{"columns":[` + columns + `],"rows":[` + rows + `],"row_count":` + count + `,"truncated":false}`
}

func TestValues(t *testing.T) {
	t.Parallel()
	db, _ := create(t)
	db.WantGoldens(t, []sqltest.Golden{
		{"9223372036854775807", "9223372036854775807"},
		{"1.5", "1.5"},
		{"2.0", "2.0"},
		{"9e999", "null"},
		{"-9e999", "null"},
		{"NULL", "null"},
		{"'blåbær'", `"blåbær"`},
		{"''", `""`},
		{"x'6869'", `"hi"`},
		{"x'ff00'", `"0xff00"`},
		{"x''", `""`},
		{"1 = 1", "1"},
		{"CAST(x'ff' AS TEXT)", `"0xff"`},
	})
}

func TestColumnsKeepWhatIsStored(t *testing.T) {
	t.Parallel()
	db, _ := create(
		t,
		"CREATE TABLE t (id INTEGER, d DATE, dt DATETIME, ts TIMESTAMP, b BOOLEAN, n DECIMAL(10,2), e DATETIME, x)",
		"INSERT INTO t VALUES (1, '2026-01-02', '2026-01-02 03:04:05', '2026-01-02T03:04:05.120Z', 1, '12.50', 1767323045, x'ff')",
		"INSERT INTO t VALUES (2, NULL, NULL, 'soon', NULL, NULL, 1.5, 'x')",
		"INSERT INTO t VALUES (3, '2025-01-01', '', x'6869', 0, 12, NULL, NULL)",
	)
	first := `[1,"2026-01-02","2026-01-02 03:04:05","2026-01-02T03:04:05.120Z",1,12.5,1767323045,"0xff"]`
	second := `[2,null,null,"soon",null,null,1.5,"x"]`
	third := `[3,"2025-01-01","","hi",0,12,null,null]`
	columns := `"id","d","dt","ts","b","n","e","x"`
	for _, sql := range []string{
		"SELECT * FROM t ORDER BY id",
		"SELECT * FROM t ORDER BY id;",
		"SELECT * FROM t ORDER BY id; -- a; b",
		"SELECT * FROM t -- a; b\n ORDER BY id ;\n",
		"WITH r AS (SELECT * FROM t) SELECT * FROM r ORDER BY id",
	} {
		db.WantQuery(t, sql, table(columns, first+","+second+","+third, "3"))
	}
	db.WantQuery(t, "SELECT * FROM t ORDER BY id DESC", table(columns, third+","+second+","+first, "3"))
	db.WantQuery(t, "SELECT * FROM t ORDER BY d IS NULL, d LIMIT 2", table(columns, third+","+first, "2"))
	db.WantQuery(t, "SELECT d AS a, d AS a, 1 AS a FROM t WHERE id = 1", table(`"a","a","a"`, `["2026-01-02","2026-01-02",1]`, "1"))
	db.WantQuery(t, "SELECT (SELECT max(d) FROM t) AS m, (SELECT d FROM t WHERE id = 3) AS s", table(`"m","s"`, `["2026-01-02","2025-01-01"]`, "1"))
	db.WantQuery(t, "SELECT d FROM t WHERE id = 1 UNION ALL SELECT dt FROM t WHERE id = 1", table(`"d"`, `["2026-01-02"],["2026-01-02 03:04:05"]`, "2"))
}

func TestResults(t *testing.T) {
	t.Parallel()
	db, _ := create(t, "CREATE TABLE empty (id INTEGER, at DATE)")
	db.WantQuery(t, "SELECT * FROM empty", table(`"id","at"`, "", "0"))

	for limit, want := range map[int]string{
		0: `{"columns":["value"],"rows":[],"row_count":0,"truncated":true}`,
		2: `{"columns":["value"],"rows":[[1],[2]],"row_count":2,"truncated":true}`,
		3: `{"columns":["value"],"rows":[[1],[2],[3]],"row_count":3,"truncated":false}`,
	} {
		got, err := db.Query(t.Context(), "SELECT value FROM (SELECT 1 AS value UNION ALL SELECT 2 UNION ALL SELECT 3)", limit)
		if err != nil || got != want {
			t.Errorf("limit %d = %s, %v, want %s", limit, got, err, want)
		}
	}
	_, err := db.Query(t.Context(), "SELECT * FROM missing_table", 1)
	sqltest.WantError(t, err, "run the sqlite statement", "missing_table")
	_, err = db.Query(t.Context(), "DELETE FROM empty", 1)
	sqltest.WantError(t, err, "use execute")
}

func TestExecute(t *testing.T) {
	t.Parallel()
	db, _ := create(t)
	for _, step := range []struct{ sql, want string }{
		{"CREATE TABLE t (id INTEGER PRIMARY KEY, n INT)", `{"rows_affected":0,"last_insert_id":0}`},
		{"INSERT INTO t (n) VALUES (1), (2)", `{"rows_affected":2,"last_insert_id":2}`},
		{"CREATE INDEX i ON t (n)", `{"rows_affected":0,"last_insert_id":2}`},
		{"SELECT * FROM t", `{"returned":{"columns":["id","n"],"rows":[[1,1],[2,2]],"row_count":2,"truncated":false},"rows_affected":0,"last_insert_id":2}`},
		{"UPDATE t SET n = 3 WHERE id = 9", `{"rows_affected":0,"last_insert_id":2}`},
		{"UPDATE t SET n = 3 RETURNING id", `{"returned":{"columns":["id"],"rows":[[1],[2]],"row_count":2,"truncated":false},"rows_affected":2,"last_insert_id":2}`},
		{"DELETE FROM t WHERE id = 9 RETURNING id", `{"returned":{"columns":["id"],"rows":[],"row_count":0,"truncated":false},"rows_affected":0,"last_insert_id":2}`},
		{"INSERT INTO t VALUES (-5, 1)", `{"rows_affected":1}`},
		{"-- nothing", `{"rows_affected":0}`},
	} {
		if got, err := db.Execute(t.Context(), step.sql); err != nil || got != step.want {
			t.Errorf("%s = %s, %v, want %s", step.sql, got, err, step.want)
		}
	}
	_, err := db.Execute(t.Context(), "CREATE TABEL x")
	sqltest.WantError(t, err, "run the sqlite statement", "syntax error")
}

func TestReturnedTimes(t *testing.T) {
	t.Parallel()
	db, _ := create(t, "CREATE TABLE t (d DATE, at DATETIME)")
	got, err := db.Execute(t.Context(), `INSERT INTO t VALUES
		('2026-01-02', '2026-01-02 03:04:05'), ('soon', '2026-01-02 03:04:05.25'), (NULL, 7) RETURNING *`)
	if want := `"rows":[["2026-01-02","2026-01-02 03:04:05"],["soon","2026-01-02 03:04:05.25"],[null,7]]`; err != nil || !strings.Contains(got, want) {
		t.Errorf("got %s, %v, want %s", got, err, want)
	}
}

func TestReturnedRowsPastTheLimit(t *testing.T) {
	t.Parallel()
	db, _ := create(t, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	got, err := db.Execute(t.Context(), "INSERT INTO t WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1500) SELECT i FROM n RETURNING id")
	if err != nil || !strings.Contains(got, `"row_count":1000,"truncated":true},"rows_affected":1500`) {
		t.Errorf("got %.100s ... %s, %v", got, got[max(0, len(got)-100):], err)
	}
	db.WantQuery(t, "SELECT COUNT(*) AS n FROM t", table(`"n"`, "[1500]", "1"))
}

func TestReturnedRowsAreRedacted(t *testing.T) {
	t.Parallel()
	db, _ := create(t, "CREATE TABLE users (id INTEGER, note TEXT)")
	db.PII = &config.PIIRules{Mode: config.PIIRedact, Columns: []string{"users.note"}}
	for _, sql := range []string{
		"INSERT INTO users VALUES (1, 'hunter2') RETURNING *",
		"INSERT INTO main.users(id, note) SELECT 1, 'hunter2' WHERE 1 NOTNULL RETURNING id, note",
		"UPDATE users SET id = 2 RETURNING note",
	} {
		if got, err := db.Execute(t.Context(), sql); err != nil || strings.Contains(got, "hunter2") || !strings.Contains(got, "[redacted]") {
			t.Errorf("%s: %s, %v", sql, got, err)
		}
	}
}

func TestSessionSettings(t *testing.T) {
	t.Parallel()
	db, _ := create(t, "CREATE TABLE p (id INTEGER PRIMARY KEY)", "CREATE TABLE c (p INT REFERENCES p)")
	_, err := db.Execute(t.Context(), "INSERT INTO c VALUES (1)")
	sqltest.WantError(t, err, "FOREIGN KEY")
	db.WantQuery(t, "SELECT timeout FROM pragma_busy_timeout", table(`"timeout"`, "[5000]", "1"))
}

func TestSchema(t *testing.T) {
	t.Parallel()
	db, path := create(t, "CREATE TABLE people (id INTEGER PRIMARY KEY, email TEXT NOT NULL DEFAULT 'x')", `CREATE TABLE "o'dd"" name" (a DATE)`)
	db.WantSchema(t, "", "", `{"engine":"sqlite","tables":`+table(`"name"`, `["o'dd\" name"],["people"]`, "2")+`}`)
	db.WantSchema(t, "", `o'dd" name`, `{"engine":"sqlite","table":"o'dd\" name","columns":`+
		table(`"cid","name","type","notnull","dflt_value","pk"`, `[0,"a","DATE",0,null,0]`, "1")+`}`)
	marked := open(t, config.Source{Path: path, PII: &config.PIIRules{Columns: []string{"email"}, Mode: config.PIIRedact}})
	marked.WantSchema(t, "", "people", `{"engine":"sqlite","table":"people","columns":`+
		table(`"cid","name","type","notnull","dflt_value","pk","pii"`, `[0,"id","INTEGER",0,null,1,false],[1,"email","TEXT",1,"'x'",0,true]`, "2")+`}`)
	_, err := db.Schema(t.Context(), "", "nope")
	sqltest.WantError(t, err, `sqlite has no table "nope"`)
}

func TestReadOnlyFile(t *testing.T) {
	t.Parallel()
	for _, journal := range []string{"DELETE", "WAL"} {
		t.Run(journal, func(t *testing.T) {
			t.Parallel()
			db, path := create(t, "PRAGMA journal_mode = "+journal, "CREATE TABLE t (id INT)", "INSERT INTO t VALUES (1)")
			readOnly := open(t, config.Source{Path: path, ReadOnly: true})
			readOnly.WantQuery(t, "SELECT id FROM t", table(`"id"`, "[1]", "1"))
			_, err := readOnly.Execute(t.Context(), "INSERT INTO t VALUES (2)")
			sqltest.WantError(t, err, "readonly")
			db.MustExecute(t, "INSERT INTO t VALUES (2)")
			readOnly.WantQuery(t, "SELECT count(*) AS n FROM t", table(`"n"`, "[2]", "1"))
		})
	}
}

func TestReadOnlyDirectory(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	directory := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "x.db")
	open(t, config.Source{DSN: "sqlite://" + path + "?mode=rwc"}).MustExecute(t, "CREATE TABLE t (id INT)")
	if err := os.Chmod(directory, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	open(t, config.Source{Path: path, ReadOnly: true}).WantQuery(t, "SELECT count(*) AS n FROM t", table(`"n"`, "[0]", "1"))
}

func TestMissingFileIsNotCreated(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing.db")
	for _, cfg := range []config.Source{{Path: path}, {Path: path, ReadOnly: true}, {DSN: "sqlite:" + path}} {
		err := open(t, cfg).Source.Ping(t.Context())
		sqltest.WantError(t, err, "missing.db", "unable to open database file")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the file was created")
	}
}

func TestDSN(t *testing.T) {
	t.Parallel()
	_, path := create(t, "CREATE TABLE t (id INT)")
	encoded := filepath.Join(filepath.Dir(path), "a%20b%3F%23%2541.db")
	for _, dsn := range []string{
		"sqlite:" + encoded, "sqlite://" + encoded, encoded, "sqlite://" + encoded + "?mode=rw&cache=shared", "sqlite://" + encoded + "?immutable=1&cache=private",
	} {
		open(t, config.Source{DSN: dsn}).WantQuery(t, "SELECT count(*) AS n FROM t", table(`"n"`, "[0]", "1"))
	}
	_, err := open(t, config.Source{DSN: "sqlite://" + encoded + "?mode=ro"}).Execute(t.Context(), "DROP TABLE t")
	sqltest.WantError(t, err, "readonly")
	for query, want := range map[string]string{"mode=x": "`mode`", "cache=x": "`cache`", "immutable=x": "`immutable`", "nope=1": `unknown parameter "nope"`} {
		_, err := New(config.Source{DSN: "sqlite:x.db?" + query}, nil)
		sqltest.WantError(t, err, "parse the sqlite dsn", want)
	}
}

func TestMemory(t *testing.T) {
	t.Parallel()
	for _, cfg := range []config.Source{{Path: ":memory:"}, {DSN: "sqlite::memory:"}, {DSN: "sqlite://:memory:"}, {DSN: "sqlite://?mode=memory"}} {
		db := open(t, cfg)
		db.MustExecute(t, "CREATE TABLE t (id INT)", "INSERT INTO t VALUES (1)")
		db.WantQuery(t, "SELECT id FROM t", table(`"id"`, "[1]", "1"))
	}
	_, err := open(t, config.Source{Path: ":memory:", ReadOnly: true}).Execute(t.Context(), "CREATE TABLE t (id INT)")
	sqltest.WantError(t, err, "readonly")
}

const endless = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT "

func TestStopsEarly(t *testing.T) {
	t.Parallel()
	db, _ := create(t)
	started := time.Now()
	got, err := db.Query(t.Context(), endless+"i FROM n", 1)
	if want := `{"columns":["i"],"rows":[[1]],"row_count":1,"truncated":true}`; err != nil || got != want {
		t.Errorf("%s, %v, want %s", got, err, want)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := db.Query(ctx, endless+"count(*) FROM n", 1); err == nil {
		t.Error("the endless query ended")
	}
	db.WantQuery(t, "SELECT 1 AS one", table(`"one"`, "[1]", "1"))
	if taken := time.Since(started); taken > 5*time.Second {
		t.Errorf("took %s", taken)
	}
}
