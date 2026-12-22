//go:build integration

package clickhouse

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func open(t *testing.T, server *sqltest.Server, change func(*config.Source)) (sqltest.Client, *sqltest.Dialer) {
	t.Helper()
	cfg := config.Source{Engine: config.ClickHouse, Host: "db.internal", User: "tester", Password: sqltest.AwkwardPassword, Database: "app", SSH: &config.SSH{}}
	if change != nil {
		change(&cfg)
	}
	dialer := &sqltest.Dialer{Target: server.Address}
	s, err := New(cfg, dialer, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return sqltest.Client{Source: s, PII: cfg.PII}, dialer
}

func TestIntegration(t *testing.T) {
	t.Parallel()
	server := sqltest.Start(t, sqltest.Image{
		Name: "clickhouse/clickhouse-server:25.8", Port: "8123", Memory: 1536 << 20, Times: 1,
		Env:   map[string]string{"CLICKHOUSE_USER": "tester", "CLICKHOUSE_PASSWORD": "start", "CLICKHOUSE_DB": "app", "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT": "1"},
		Ready: "Logging errors to",
	})
	admin, _ := open(t, server, func(cfg *config.Source) { cfg.Password = "start" })
	sqltest.Eventually(t, func() bool { return admin.Source.Ping(t.Context()) == nil })
	quoted := strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(sqltest.AwkwardPassword)
	admin.MustExecute(t, "CREATE USER me IDENTIFIED BY '"+quoted+"'", "GRANT SELECT, INSERT, CREATE, DROP, SHOW, REMOTE, URL ON *.* TO me")
	db, dialer := open(t, server, func(cfg *config.Source) { cfg.User = "me" })
	t.Run("goldens", func(t *testing.T) { testGoldens(t, db) })
	t.Run("results", func(t *testing.T) { testResults(t, db) })
	t.Run("execute", func(t *testing.T) { testExecute(t, db) })
	t.Run("read only", func(t *testing.T) { testReadOnly(t, db) })
	t.Run("schema", func(t *testing.T) { testSchema(t, db) })
	t.Run("stopping", func(t *testing.T) { testStopping(t, admin) })
	t.Run("connecting", func(t *testing.T) { testConnecting(t, server, dialer) })
	t.Run("restart", func(t *testing.T) {
		server.Restart(t, admin.Source.Ping)
		db.WantQuery(t, "SELECT 1 AS one", `{"columns":["one"],"rows":[[1]],"row_count":1,"truncated":false}`)
	})
}

func testGoldens(t *testing.T, db sqltest.Client) {
	db.WantGoldens(t, []sqltest.Golden{
		{"true", "true"},
		{"toInt8(-128)", "-128"},
		{"toInt64('-9223372036854775808')", "-9223372036854775808"},
		{"toUInt64('18446744073709551615')", "18446744073709551615"},
		{"toInt128(-5)", "-5"},
		{"toInt128('170141183460469231731687303715884105727')", `"170141183460469231731687303715884105727"`},
		{"toUInt256('115792089237316195423570985008687907853269984665640564039457584007913129639935')", `"115792089237316195423570985008687907853269984665640564039457584007913129639935"`},
		{"[toInt256('-123456789012345678901234567890'), 1]", `["-123456789012345678901234567890",1]`},
		{"toDecimal64('12.50', 2)", "12.5"},
		{"toDecimal128('1234567890123456789012345678.0123456789', 10)", `"1234567890123456789012345678.0123456789"`},
		{"toFloat32(0.1)", "0.1"},
		{"toFloat64(0.1)", "0.1"},
		{"pi()", "3.141592653589793"},
		{"1e300", "1e+300"},
		{"toFloat64('2.5e-300')", "2.5e-300"},
		{"nan", "null"},
		{"[inf, -inf]", "[null,null]"},
		{"NULL", "null"},
		{"'blåbær \"\\\\\n'", `"blåbær \"\\\n"`},
		{"toFixedString('ab', 4)", `"ab\u0000\u0000"`},
		{"toDate('2026-01-02')", `"2026-01-02"`},
		{"toDateTime('2026-01-02 03:04:05', 'UTC')", `"2026-01-02 03:04:05"`},
		{"toDateTime64('2026-01-02 03:04:05.12', 3, 'UTC')", `"2026-01-02 03:04:05.120"`},
		{"toUUID('123e4567-e89b-12d3-a456-426655440000')", `"123e4567-e89b-12d3-a456-426655440000"`},
		{"toIPv4('10.0.0.1')", `"10.0.0.1"`},
		{"map('k', 1, 'k', 2)", `{"k":2}`},
		{"(1, 'x')", `[1,"x"]`},
		{"toLowCardinality('x')", `"x"`},
	})
}

func testResults(t *testing.T, db sqltest.Client) {
	one := `{"columns":["one"],"rows":[[1]],"row_count":1,"truncated":false}`
	for _, sql := range []string{"SELECT 1 AS one -- FORMAT CSV", "SELECT 1 AS one; ", "SELECT 1 AS one;", "SELECT 1 AS one /* note */", "SELECT 1 AS one FORMAT JSONCompact", "SELECT 1 AS one SETTINGS max_threads = 1"} {
		db.WantQuery(t, sql, one)
	}
	db.WantQuery(t, "SELECT 'FORMAT CSV' AS format", `{"columns":["format"],"rows":[["FORMAT CSV"]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "SELECT 1 AS a WHERE 0", `{"columns":["a"],"rows":[],"row_count":0,"truncated":false}`)
	for sql, parts := range map[string][]string{
		"SELECT 1 FORMAT CSV":       {"CSV", "FORMAT clause"},
		"SELECT * FROM missing":     {"run the clickhouse statement: Code: 60. DB::Exception", "missing"},
		"SELECT 1 FROM system.none": {"system.none"},
		"SELECT throwIf(number = 300000, 'boom'), repeat('x', 9) FROM numbers(1000000) WHERE number % 1000 = 0 SETTINGS max_block_size = 1000":                            {"boom"},
		"SELECT throwIf(number = 300000, 'boom') FROM numbers(1000000) WHERE number % 1000 = 0 SETTINGS max_block_size = 1000, http_write_exception_in_output_format = 0": {"boom"},
	} {
		_, err := db.Query(t.Context(), sql, 10000)
		sqltest.WantError(t, err, parts...)
	}
	got, err := db.Query(t.Context(), "SELECT number FROM system.numbers", 2)
	if want := `{"columns":["number"],"rows":[[0],[1]],"row_count":2,"truncated":true}`; err != nil || got != want {
		t.Errorf("got %s, %v; want %s", got, err, want)
	}
}

func testExecute(t *testing.T, db sqltest.Client) {
	for _, sql := range []string{
		"CREATE TABLE people (id Int32, email Nullable(String)) ENGINE = Memory",
		"INSERT INTO people VALUES (1, 'a@b.co'), (2, NULL)",
		"INSERT INTO people FORMAT JSONEachRow {\"id\":3}\n",
		"SELECT * FROM people FORMAT CSV",
	} {
		if got, err := db.Execute(t.Context(), sql); err != nil || got != `{"rows_affected":0}` {
			t.Errorf("%s: %s, %v", sql, got, err)
		}
	}
	db.WantQuery(t, "SELECT count() AS n FROM people", `{"columns":["n"],"rows":[[3]],"row_count":1,"truncated":false}`)
	_, err := db.Execute(t.Context(), "SELECT throwIf(number = 300000, 'boom') FROM numbers(1000000) SETTINGS max_block_size = 1000")
	sqltest.WantError(t, err, "boom")
	_, err = db.Execute(t.Context(), "CREATE TABEL x")
	sqltest.WantError(t, err, "Syntax error")
}

func testReadOnly(t *testing.T, db sqltest.Client) {
	src, ok := db.Source.(*Source)
	if !ok {
		t.Fatal("not a clickhouse source")
	}
	for _, sql := range []string{"INSERT INTO people VALUES (9, '')", "CREATE TABLE x (a Int8) ENGINE = Memory", "SELECT 1 SETTINGS readonly = 0"} {
		_, err := src.send(t.Context(), sql, src.server.reading("", 1)) //nolint:bodyclose // it must fail
		sqltest.WantError(t, err, "readonly")
	}
	// The server's own setting lets this one pass, so the guard has to stop it.
	_, err := db.Query(t.Context(), "INSERT INTO FUNCTION url('http://127.0.0.1:1/', 'CSV', 'a Int8') VALUES (1)", 1)
	sqltest.WantError(t, err, "read-only")
	db.WantQuery(t, "SELECT * FROM url('http://127.0.0.1:8123/ping', 'LineAsString')", `{"columns":["line"],"rows":[["Ok."]],"row_count":1,"truncated":false}`)
}

func testSchema(t *testing.T, db sqltest.Client) {
	db.MustExecute(t, "CREATE TABLE `odd ``\\\\ name` (`a b` Int8) ENGINE = Memory", "CREATE DATABASE other", "CREATE TABLE other.t (x Int8) ENGINE = Memory")
	db.WantSchema(t, "other", "", `{"engine":"clickhouse","tables":{"columns":["name"],"rows":[["t"]],"row_count":1,"truncated":false}}`)
	const columns = `"columns":["name","type","default_type","default_expression","comment","codec_expression","ttl_expression"]`
	db.WantSchema(t, "other", "t", `{"engine":"clickhouse","table":"t","columns":{`+columns+`,"rows":[["x","Int8","","","","",""]],"row_count":1,"truncated":false}}`)
	db.WantSchema(t, "", "odd `\\ name", `{"engine":"clickhouse","table":"odd `+"`"+`\\ name","columns":{`+columns+`,"rows":[["a b","Int8","","","","",""]],"row_count":1,"truncated":false}}`)
	for _, name := range []string{"missing", "x` SETTINGS a"} {
		_, err := db.Schema(t.Context(), "", name)
		sqltest.WantError(t, err, "Code: 60")
	}
}

func testStopping(t *testing.T, db sqltest.Client) {
	running := func(marker string) bool {
		got, err := db.Query(t.Context(), "SELECT count() FROM system.processes WHERE query LIKE '%"+marker+"%' AND query NOT LIKE '%system.processes%'", 1)
		if err != nil {
			t.Fatal(err)
		}
		return !strings.Contains(got, "[[0]]")
	}
	for name, run := range map[string]func(context.Context, string) (string, error){
		"query":   func(ctx context.Context, sql string) (string, error) { return db.Query(ctx, sql, 1) },
		"execute": db.Execute,
	} {
		marker := "stop_" + name
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := run(ctx, fmt.Sprintf("SELECT sum(sleepEachRow(0.05)) AS %s FROM numbers(2000) SETTINGS max_block_size = 5, function_sleep_max_microseconds_per_block = 0", marker))
			done <- err
		}()
		sqltest.Eventually(t, func() bool { return running(marker) })
		cancel()
		sqltest.WantError(t, <-done, "canceled")
		start := time.Now()
		sqltest.Eventually(t, func() bool { return !running(marker) })
		t.Logf("%s stopped after %s", name, time.Since(start))
	}
	got, err := db.Query(t.Context(), "SELECT number AS stop_limit, sleepEachRow(0.01) FROM system.numbers SETTINGS max_block_size = 10", 3)
	if err != nil || !strings.Contains(got, `"row_count":3,"truncated":true`) {
		t.Errorf("got %s, %v", got, err)
	}
	sqltest.Eventually(t, func() bool { return !running("stop_limit") })
}

func testConnecting(t *testing.T, server *sqltest.Server, dialer *sqltest.Dialer) {
	for _, address := range dialer.Asked() {
		if address != "tcp db.internal:8123" {
			t.Errorf("dialed %s", address)
		}
	}
	db, _ := open(t, server, func(cfg *config.Source) {
		*cfg = config.Source{Engine: config.ClickHouse, DSN: "http://tester:start@db.internal/?database=system&max_threads=2", SSH: cfg.SSH}
	})
	db.WantQuery(t, "SELECT currentDatabase() AS d, currentUser() AS u, getSetting('max_threads') AS n", `{"columns":["d","u","n"],"rows":[["system","tester",2]],"row_count":1,"truncated":false}`)
	db, _ = open(t, server, func(cfg *config.Source) { cfg.Password = "hunter2" })
	err := db.Source.Ping(t.Context())
	sqltest.WantError(t, err, "Authentication failed")
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error shows the password: %v", err)
	}
}
