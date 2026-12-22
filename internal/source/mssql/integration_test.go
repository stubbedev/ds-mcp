//go:build integration

package mssql

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

const password = `P@ss;w/rd'"{}#1`

func login(extra string) string {
	return "Server=tcp:db.internal;User Id=sa;Password='" + strings.ReplaceAll(password, "'", "''") + "';" + extra
}

func TestIntegration(t *testing.T) {
	t.Parallel()
	server := sqltest.Start(t, sqltest.Image{
		Name: "mcr.microsoft.com/mssql/server:2022-latest", Port: "1433", Memory: 2048 << 20, Times: 1,
		Env:   map[string]string{"ACCEPT_EULA": "Y", "MSSQL_SA_PASSWORD": password, "MSSQL_MEMORY_LIMIT_MB": "1200", "MSSQL_PID": "Developer"},
		Ready: "Recovery is complete",
	})
	dialer := &sqltest.Dialer{Target: server.Address}
	db := open(t, config.Source{DSN: login("Database=tempdb;TrustServerCertificate=true")}, dialer)
	sqltest.Eventually(t, func() bool { return db.Source.Ping(t.Context()) == nil })
	t.Run("goldens", func(t *testing.T) { testGoldens(t, db) })
	t.Run("results", func(t *testing.T) { testResults(t, db) })
	t.Run("execute", func(t *testing.T) { testExecute(t, db) })
	t.Run("schema", func(t *testing.T) { testSchema(t, db) })
	t.Run("connecting", func(t *testing.T) { testConnecting(t, server) })
	t.Run("stopping", func(t *testing.T) { testStopping(t, db, dialer) })
	t.Run("restart", func(t *testing.T) {
		server.Restart(t, open(t, config.Source{DSN: login("TrustServerCertificate=true")}, &sqltest.Dialer{Target: server.Address}).Source.Ping)
		db.WantQuery(t, "SELECT 1 AS one", `{"columns":["one"],"rows":[[1]],"row_count":1,"truncated":false}`)
	})
	for _, address := range dialer.Asked() {
		if address != "tcp db.internal:1433" {
			t.Errorf("dialed %s", address)
		}
	}
}

func testGoldens(t *testing.T, db sqltest.Client) {
	cast := func(value, kind, want string) sqltest.Golden {
		return sqltest.Golden{"CAST(" + value + " AS " + kind + ")", want}
	}
	goldens := []sqltest.Golden{
		cast("1", "bit", "true"),
		cast("255", "tinyint", "255"),
		cast("-32768", "smallint", "-32768"),
		cast("-2147483648", "int", "-2147483648"),
		cast("9223372036854775807", "bigint", "9223372036854775807"),
		cast("12.50", "decimal(10,2)", `"12.50"`),
		cast("-0.05", "decimal(10,2)", `"-0.05"`),
		cast("99999999999999999999999999999999999999", "decimal(38,0)", `"99999999999999999999999999999999999999"`),
		cast("-0.99999999999999999999999999999999999999", "decimal(38,38)", `"-0.99999999999999999999999999999999999999"`),
		cast("0", "numeric(5,3)", `"0.000"`),
		cast("12.5", "money", "12.5"),
		cast("-0.0001", "money", "-0.0001"),
		cast("922337203685477.5807", "money", `"922337203685477.5807"`),
		cast("-214748.3648", "smallmoney", "-214748.3648"),
		cast("0.1", "real", "0.10000000149011612"),
		cast("0.1", "float", "0.1"),
		cast("1", "float", "1.0"),
		cast("1.7976931348623157E308", "float", "1.7976931348623157e+308"),
		cast("'ab'", "char(4)", `"ab  "`),
		cast("N'blåbær 🫐'", "nvarchar(20)", `"blåbær 🫐"`),
		cast("''", "varchar(5)", `""`),
		cast("N'x'", "nvarchar(max)", `"x"`),
		cast("'x'", "varchar(max)", `"x"`),
		cast("'x'", "text", `"x"`),
		cast("N'æ'", "ntext", `"æ"`),
		cast("0xff00", "binary(2)", `"0xff00"`),
		cast("0x6869", "varbinary(10)", `"hi"`),
		cast("0xff", "varbinary(max)", `"0xff"`),
		cast("0xff", "image", `"0xff"`),
		cast("'0001-01-01'", "date", `"0001-01-01"`),
		cast("'9999-12-31'", "date", `"9999-12-31"`),
		cast("'03:04:05.1234567'", "time", `"03:04:05.123456700"`),
		cast("'03:04:05.12'", "time(2)", `"03:04:05.120"`),
		cast("'03:04:05'", "time(0)", `"03:04:05"`),
		cast("'2026-01-02T03:04:05.123'", "datetime", `"2026-01-02 03:04:05.123333333"`),
		cast("'2026-01-02T03:04:05'", "datetime", `"2026-01-02 03:04:05"`),
		cast("'2026-01-02T03:04:05.997'", "datetime", `"2026-01-02 03:04:05.996666666"`),
		cast("'1753-01-01T23:59:59.997'", "datetime", `"1753-01-01 23:59:59.996666666"`),
		cast("'2026-01-02T03:04:00'", "smalldatetime", `"2026-01-02 03:04:00"`),
		cast("'2026-01-02T03:04:05.1234567'", "datetime2", `"2026-01-02 03:04:05.123456700"`),
		cast("'2026-01-02T03:04:05.123'", "datetime2(3)", `"2026-01-02 03:04:05.123"`),
		cast("'2026-01-02T03:04:05'", "datetime2(0)", `"2026-01-02 03:04:05"`),
		cast("'2026-01-02T03:04:05+02:00'", "datetimeoffset", `"2026-01-02T01:04:05+00:00"`),
		cast("'2026-01-02T03:04:05.5-05:30'", "datetimeoffset(1)", `"2026-01-02T08:34:05.500+00:00"`),
		cast("'2026-01-02T03:04:05+00:00'", "datetimeoffset", `"2026-01-02T03:04:05+00:00"`),
		cast("'123E4567-E89B-12D3-A456-426655440000'", "uniqueidentifier", `"123e4567-e89b-12d3-a456-426655440000"`),
		cast("'<a>1</a>'", "xml", `"<a>1</a>"`),
		cast("CAST(1 AS int)", "sql_variant", "1"),
		cast("N'x'", "sql_variant", `"x"`),
		cast("CAST(12.50 AS decimal(5,2))", "sql_variant", `"12.50"`),
		cast("CAST('2026-01-02T03:04:05' AS datetime2)", "sql_variant", `"2026-01-02 03:04:05"`),
		cast("CAST('2026-01-02T03:04:05+02:00' AS datetimeoffset)", "sql_variant", `"2026-01-02T01:04:05+00:00"`),
		cast("'/1/'", "hierarchyid", `"0x58"`),
		cast("CAST('/1/' AS hierarchyid)", "nvarchar(9)", `"/1/"`),
		cast("'POINT (1 2)'", "geometry", `"0x00000000010c000000000000f03f0000000000000040"`),
		cast("CAST('POINT (1 2)' AS geography)", "nvarchar(max)", `"POINT (1 2)"`),
		{"NULL", "null"},
	}
	for _, kind := range []string{"bit", "int", "decimal(5,2)", "money", "float", "nvarchar(max)", "varbinary(max)", "text", "image", "date", "time", "datetime", "datetime2", "datetimeoffset", "uniqueidentifier", "xml", "sql_variant", "hierarchyid", "geometry"} {
		goldens = append(goldens, cast("NULL", kind, "null"))
	}
	db.WantGoldens(t, goldens)
}

func testResults(t *testing.T, db sqltest.Client) {
	db.WantQuery(t, "SELECT 1, 2 AS a, 3 AS a", `{"columns":["","a","a"],"rows":[[1,2,3]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "SELECT name FROM sys.objects WHERE 1 = 0", `{"columns":["name"],"rows":[],"row_count":0,"truncated":false}`)
	db.WantQuery(t, "WITH x AS (SELECT 1 AS one) SELECT one FROM x;", `{"columns":["one"],"rows":[[1]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "SELECT LEN(REPLICATE(CAST(N'æ' AS nvarchar(max)), 100000)) AS n", `{"columns":["n"],"rows":[[100000]],"row_count":1,"truncated":false}`)
	got, err := db.Query(t.Context(), "SELECT 1 AS n FROM sys.all_columns a, sys.all_columns b", 2)
	if want := `{"columns":["n"],"rows":[[1],[1]],"row_count":2,"truncated":true}`; err != nil || got != want {
		t.Errorf("got %s, %v; want %s", got, err, want)
	}
	_, err = db.Query(t.Context(), "SELECT * FROM missing_table", 1)
	sqltest.WantError(t, err, "run the mssql statement", "missing_table", "(208)")
	_, err = db.Query(t.Context(), "SELECT 1 / (a.column_id - 5) AS n FROM sys.all_columns a", 10000)
	sqltest.WantError(t, err, "Divide by zero", "(8134)")
	db.PII = &config.PIIRules{Columns: []string{"email"}, Mode: config.PIIRedact}
	db.WantQuery(t, "SELECT 'x' AS email, 1 AS id", `{"columns":["email","id"],"rows":[["[redacted]",1]],"row_count":1,"truncated":false}`)
}

func testExecute(t *testing.T, db sqltest.Client) {
	for _, test := range [][2]string{
		{"CREATE TABLE people (id int, email varchar(100) NOT NULL DEFAULT 'x')", "0"},
		{"INSERT INTO people (id) VALUES (1), (2)", "2"},
		{"INSERT INTO people (id) VALUES (3); UPDATE people SET email = 'y'; DELETE FROM people WHERE id = 99", "4"},
		{"PRINT 'hello'; RAISERROR('note', 5, 1); INSERT INTO people (id) VALUES (5); PRINT 'bye'", "1"},
		{"CREATE PROCEDURE add_person AS INSERT INTO people (id) VALUES (6)", "0"},
		{"EXEC add_person", "1"},
		{"add_person", "1"},
		{"CHECKPOINT", "0"},
		{"DECLARE @x int = 7; INSERT INTO people (id) VALUES (@x)", "1"},
		{"SET NOCOUNT ON; USE master", "0"},
		{"DELETE FROM people WHERE id = 7", "1"},
	} {
		if got, err := db.Execute(t.Context(), test[0]); err != nil || got != `{"rows_affected":`+test[1]+`}` {
			t.Errorf("%s: %s, %v; want %s", test[0], got, err, test[1])
		}
	}
	for sql, want := range map[string]string{
		"INSERT INTO people (id) OUTPUT inserted.id VALUES (4)":                        `{"returned":{"columns":["id"],"rows":[[4]],"row_count":1,"truncated":false},"rows_affected":1}`,
		"UPDATE people SET id = id OUTPUT deleted.id WHERE id = 99; SELECT 1 AS other": `{"returned":{"columns":["id"],"rows":[],"row_count":0,"truncated":false},"rows_affected":1}`,
	} {
		if got, err := db.Execute(t.Context(), sql); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", sql, got, err, want)
		}
	}
	many := "WITH n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000) INSERT INTO #many OUTPUT inserted.i SELECT i FROM n OPTION (MAXRECURSION 0)"
	got, err := db.Execute(t.Context(), "CREATE TABLE #many (i int); "+many+"; INSERT INTO people (id) SELECT 10 FROM #many WHERE i = 20000; DELETE FROM people WHERE id = 10")
	if err != nil || !strings.HasSuffix(got, `"row_count":1000,"truncated":true},"rows_affected":20002}`) {
		t.Errorf("many rows: ...%s, %v", got[max(0, len(got)-200):], err)
	}
	got, err = db.Execute(t.Context(), "SELECT 1 AS a; SELECT 2 AS b; INSERT INTO people (id) OUTPUT inserted.id VALUES (11); DELETE FROM people WHERE id = 11")
	if want := `{"returned":{"columns":["a"],"rows":[[1]],"row_count":1,"truncated":false},"rows_affected":4}`; err != nil || got != want {
		t.Errorf("several results: %s, %v; want %s", got, err, want)
	}
	_, err = db.Execute(t.Context(), "SELECT 1 AS a; SELECT 1 / 0 AS b")
	sqltest.WantError(t, err, "Divide by zero")
	_, err = db.Execute(t.Context(), "INSERT INTO people (id, email) VALUES (8, NULL); INSERT INTO people (id) VALUES (9)")
	sqltest.WantError(t, err, "email", "(515)")
	db.WantQuery(t, "SELECT COUNT(*) AS n FROM people", `{"columns":["n"],"rows":[[8]],"row_count":1,"truncated":false}`)
}

func testSchema(t *testing.T, db sqltest.Client) {
	db.MustExecute(
		t, "DROP PROCEDURE add_person; DROP TABLE people", "CREATE DATABASE [a]]b]",
		"USE [a]]b]; EXEC('CREATE SCHEMA s2'); EXEC('CREATE SCHEMA s3')",
		"USE [a]]b]; CREATE TABLE dbo.u (id int NOT NULL, email nvarchar(9) DEFAULT 'x'); CREATE TABLE s2.u (other int); CREATE TABLE s2.w (a int); CREATE TABLE s3.w (b int); CREATE TABLE s3.only_here (c int); CREATE TABLE s3.[a.b'c] (d int)",
	)
	const catalog = "a]b"
	description := func(table, rows string, count int) string {
		return fmt.Sprintf(`{"engine":"mssql","table":%q,"columns":{"columns":["column_name","data_type","is_nullable","column_default"],"rows":[%s],"row_count":%d,"truncated":false}}`, table, rows, count)
	}
	db.WantSchema(t, catalog, "", `{"engine":"mssql","tables":{"columns":["table_schema","table_name"],"rows":[["dbo","u"],["s2","u"],["s2","w"],["s3","a.b'c"],["s3","only_here"],["s3","w"]],"row_count":6,"truncated":false}}`)
	db.WantSchema(t, catalog, "u", description("u", `["id","int","NO",null],["email","nvarchar","YES","('x')"]`, 2))
	db.WantSchema(t, catalog, "s2.u", description("s2.u", `["other","int","YES",null]`, 1))
	db.WantSchema(t, catalog, "only_here", description("only_here", `["c","int","YES",null]`, 1))
	db.WantSchema(t, catalog, "a.b'c", description("a.b'c", `["d","int","YES",null]`, 1))
	for table, parts := range map[string][]string{
		"w":            {"s2, s3", "write schema.table"},
		"missing":      {`mssql has no table "missing"`},
		"s2.missing":   {`"missing" in the schema "s2"`},
		"x' OR 1=1 --": {"mssql has no table"},
	} {
		_, err := db.Schema(t.Context(), catalog, table)
		sqltest.WantError(t, err, parts...)
	}
	_, err := db.Schema(t.Context(), "nowhere", "")
	sqltest.WantError(t, err, "nowhere")
	db.PII = &config.PIIRules{Columns: []string{"email"}, Mode: config.PIIRedact}
	got, err := db.Schema(t.Context(), catalog, "u")
	if err != nil || !strings.Contains(got, `["email","nvarchar","YES","('x')",true]`) || !strings.Contains(got, `null,false]`) {
		t.Errorf("got %s, %v", got, err)
	}
}

func testConnecting(t *testing.T, server *sqltest.Server) {
	dialer := &sqltest.Dialer{Target: server.Address}
	for name, cfg := range map[string]config.Source{
		"fields":          {User: "sa", Password: password},
		"default":         {DSN: login("")},
		"encrypted":       {DSN: login("Encrypt=true")},
		"wrong authority": {DSN: login("HostNameInCertificate=other")},
	} {
		err := open(t, cfg, dialer).Source.Ping(t.Context())
		t.Log(name)
		sqltest.WantError(t, err, "not trusted", "TrustServerCertificate=true")
	}
	for extra, encrypted := range map[string]string{"TrustServerCertificate=true": "FALSE", "TrustServerCertificate=true;Encrypt=true": "TRUE", "Encrypt=DANGER_PLAINTEXT": "FALSE"} {
		db := open(t, config.Source{DSN: login(extra)}, dialer)
		db.WantQuery(t, "SELECT encrypt_option AS e, APP_NAME() AS a, DB_NAME() AS d FROM sys.dm_exec_connections WHERE session_id = @@SPID",
			`{"columns":["e","a","d"],"rows":[["`+encrypted+`","ds-mcp","master"]],"row_count":1,"truncated":false}`)
	}
	err := open(t, config.Source{DSN: "Server=x;User Id=sa;Password=hunter2;TrustServerCertificate=true"}, dialer).Source.Ping(t.Context())
	sqltest.WantError(t, err, "Login failed", "18456")
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error shows the password: %v", err)
	}
}

func testStopping(t *testing.T, db sqltest.Client, dialer *sqltest.Dialer) {
	running := func(marker string) bool {
		got, err := db.Query(t.Context(), "SELECT COUNT(*) FROM sys.dm_exec_requests r CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) s WHERE r.session_id <> @@SPID AND s.text LIKE '%"+marker+"%'", 1)
		if err != nil {
			t.Fatal(err)
		}
		return !strings.Contains(got, "[[0]]")
	}
	const slow = "SELECT COUNT_BIG(*) AS %s FROM sys.all_columns a, sys.all_columns b, sys.all_columns c"
	for name, run := range map[string]func(context.Context, string) (string, error){
		"query":   func(ctx context.Context, sql string) (string, error) { return db.Query(ctx, sql, 1) },
		"execute": db.Execute,
	} {
		marker := "stop_" + name
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := run(ctx, fmt.Sprintf(slow, marker))
			done <- err
		}()
		sqltest.Eventually(t, func() bool { return running(marker) })
		start := time.Now()
		cancel()
		sqltest.WantError(t, <-done, "canceled")
		sqltest.Eventually(t, func() bool { return !running(marker) })
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s stopped after %s", name, took)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := db.Query(ctx, fmt.Sprintf(slow, "deadline"), 1)
	sqltest.WantError(t, err, "deadline exceeded")

	var group sync.WaitGroup
	for i := range 40 {
		group.Go(func() {
			got, err := db.Query(t.Context(), fmt.Sprintf("SELECT %d AS n FROM sys.all_columns a, sys.all_columns b", i), 1)
			if want := fmt.Sprintf(`{"columns":["n"],"rows":[[%d]],"row_count":1,"truncated":true}`, i); err != nil || got != want {
				t.Errorf("got %s, %v; want %s", got, err, want)
			}
		})
	}
	group.Wait()
	if n := dialer.Open(); n > 8 {
		t.Errorf("%d connections are open", n)
	}
}
