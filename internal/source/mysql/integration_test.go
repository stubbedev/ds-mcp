//go:build integration

package mysql

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

// rootPassword has what a URL must escape; the images fail on quotes and backslashes.
const rootPassword = `p@ss:w/rd%41#1? &=`

type target struct {
	*sqltest.Server
	engine config.Engine
}

func (server target) open(t *testing.T, change func(*config.Source)) (sqltest.Client, *sqltest.Dialer) {
	t.Helper()
	cfg := config.Source{Engine: server.engine, Host: "db.internal", User: "root", Password: rootPassword, Database: "app"}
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
	for engine, image := range map[config.Engine]sqltest.Image{
		config.MySQL:   {Name: "mysql:9", Env: map[string]string{"MYSQL_ROOT_PASSWORD": rootPassword, "MYSQL_DATABASE": "app"}, Ready: "port: 3306  MySQL Community Server"},
		config.MariaDB: {Name: "mariadb:11", Env: map[string]string{"MARIADB_ROOT_PASSWORD": rootPassword, "MARIADB_DATABASE": "app"}, Ready: "port: 3306  mariadb.org binary distribution"},
	} {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			image.Port, image.Memory, image.Times = "3306", 1<<30, 1
			image.Args = []string{"--innodb-buffer-pool-size=64M", "--performance-schema=OFF", "--log-bin-trust-function-creators=1", "--local-infile=1"}
			server := target{sqltest.Start(t, image), engine}
			db, dialer := server.open(t, nil)
			t.Run("goldens", func(t *testing.T) { testGoldens(t, server, db) })
			t.Run("session", func(t *testing.T) { testSession(t, server, db) })
			t.Run("credentials", func(t *testing.T) { testCredentials(t, server, db) })
			t.Run("results", func(t *testing.T) { testResults(t, db) })
			t.Run("execute", func(t *testing.T) { testExecute(t, db) })
			if engine == config.MariaDB {
				t.Run("returning", func(t *testing.T) { testReturning(t, db) })
			}
			t.Run("read only", func(t *testing.T) { testReadOnly(t, server, db) })
			t.Run("schema", func(t *testing.T) { testSchema(t, server, db) })
			t.Run("stopping", func(t *testing.T) { testStopping(t, db, dialer) })
			t.Run("restart", func(t *testing.T) { testRestart(t, server, db) })
		})
	}
}

type typed struct{ ddl, literal, want string }

func testGoldens(t *testing.T, server target, db sqltest.Client) {
	columns := []typed{
		{"BOOL", "TRUE", "1"},
		{"TINYINT", "-128", "-128"},
		{"TINYINT UNSIGNED", "255", "255"},
		{"SMALLINT", "-32768", "-32768"},
		{"MEDIUMINT", "8388607", "8388607"},
		{"INT UNSIGNED", "4294967295", "4294967295"},
		{"BIGINT", "-9223372036854775808", "-9223372036854775808"},
		{"BIGINT UNSIGNED", "18446744073709551615", "18446744073709551615"},
		{"DECIMAL(10,2)", "12.50", `"12.50"`},
		{"DECIMAL(65,30)", "12345678901234567890123456789012345.123456789012345678901234567891", `"12345678901234567890123456789012345.123456789012345678901234567891"`},
		{"FLOAT", "0.1", "0.10000000149011612"},
		{"FLOAT", "16777216", "16777216.0"},
		{"DOUBLE", "0.1", "0.1"},
		{"BIT(8)", "b'101'", "5"},
		{"BIT(64)", "0xFFFFFFFFFFFFFFFF", "18446744073709551615"},
		{"CHAR(5)", "'ab'", `"ab"`},
		{"VARCHAR(20)", "'blåbær 🫐'", `"blåbær 🫐"`},
		{"TEXT", "'long'", `"long"`},
		{"TEXT", "''", `""`},
		{"BINARY(2)", "x'ff00'", `"0xff00"`},
		{"VARBINARY(10)", "'hi'", `"hi"`},
		{"BLOB", "x'fffe'", `"0xfffe"`},
		{"DATE", "'2026-01-02'", `"2026-01-02"`},
		{"TIME", "'03:04:05'", `"03:04:05"`},
		{"TIME(6)", "'03:04:05.123456'", `"03:04:05.123456"`},
		{"TIME(6)", "'03:04:05'", `"03:04:05"`},
		{"TIME", "'-100:00:01'", `"-100:00:01"`},
		{"DATETIME", "'2026-01-02 03:04:05'", `"2026-01-02T03:04:05+00:00"`},
		{"DATETIME(6)", "'2026-01-02 03:04:05.123456'", `"2026-01-02T03:04:05.123456+00:00"`},
		{"DATETIME(6)", "'2026-01-02'", `"2026-01-02T00:00:00+00:00"`},
		{"DATETIME(2)", "'2026-01-02 03:04:05.12'", `"2026-01-02T03:04:05.120+00:00"`},
		{"TIMESTAMP NULL", "'2026-01-02 03:04:05'", `"2026-01-02T03:04:05+00:00"`},
		{"YEAR", "2026", "2026"},
		{"ENUM('a','b')", "'b'", `"b"`},
		{"SET('a','b')", "'a,b'", `"a,b"`},
		{"POINT", "ST_GeomFromText('POINT(0 -1.5)')", `"POINT(0 -1.5)"`},
		{"GEOMETRY", "ST_GeomFromText('LINESTRING(0 0,1 1)', 4326)", `"LINESTRING(0 0,1 1)"`},
		{"GEOMETRY", "ST_GeomFromText('POLYGON((0 0,4 0,4 4,0 0),(1 1,2 1,2 2,1 1))')", `"POLYGON((0 0,4 0,4 4,0 0),(1 1,2 1,2 2,1 1))"`},
		{"GEOMETRY", "ST_GeomFromText('MULTIPOINT(0 0,1 1)')", `"MULTIPOINT((0 0),(1 1))"`},
		{"GEOMETRY", "ST_GeomFromText('MULTIPOLYGON(((0 0,4 0,4 4,0 0)))')", `"MULTIPOLYGON(((0 0,4 0,4 4,0 0)))"`},
		{"GEOMETRY", "ST_GeomFromText('GEOMETRYCOLLECTION(POINT(1 1),LINESTRING(0 0,1 1))')", `"GEOMETRYCOLLECTION(POINT(1 1),LINESTRING(0 0,1 1))"`},
	}
	if server.engine == config.MySQL {
		columns = append(columns,
			typed{"JSON", `'{"a":[1,2.5,null]}'`, `{"a":[1,2.5,null]}`},
			typed{"VECTOR(2)", "TO_VECTOR('[1,-0.5]')", "[1.0,-0.5]"})
	} else {
		columns = append(columns,
			typed{"JSON", `'{"a":[1,2.5,null]}'`, `"{\"a\":[1,2.5,null]}"`},
			typed{"UUID", "'123e4567-e89b-12d3-a456-426655440000'", `"123e4567-e89b-12d3-a456-426655440000"`},
			typed{"INET6", "'2001:db8::1'", `"2001:db8::1"`})
	}
	var ddl, literals, nulls []string
	for i, c := range columns {
		ddl = append(ddl, fmt.Sprintf("c%d %s", i, c.ddl))
		literals, nulls = append(literals, c.literal), append(nulls, "NULL")
	}
	db.MustExecute(
		t,
		"CREATE TABLE types (id INT, "+strings.Join(ddl, ", ")+") DEFAULT CHARSET utf8mb4",
		"INSERT INTO types VALUES (1, "+strings.Join(literals, ", ")+")",
		"INSERT INTO types VALUES (2, "+strings.Join(nulls, ", ")+")",
	)
	for i, c := range columns {
		db.WantQuery(t, fmt.Sprintf("SELECT c%d FROM types ORDER BY id", i),
			fmt.Sprintf(`{"columns":["c%d"],"rows":[[%s],[null]],"row_count":2,"truncated":false}`, i, c.want))
	}
	db.WantGoldens(t, []sqltest.Golden{
		{"1.5", `"1.5"`},
		{"1e0", "1.0"},
		{"NULL", "null"},
		{"1 = 1", "1"},
		{"(SELECT SUM(1) FROM types)", `"2"`},
		{"'a' || 'b'", `"ab"`},
		{"CAST('0000-00-00 00:00:00' AS CHAR)", `"0000-00-00 00:00:00"`},
	})
}

func testSession(t *testing.T, server target, db sqltest.Client) {
	db.WantGoldens(t, []sqltest.Golden{
		{"@@time_zone", `"+00:00"`},
		{"@@sql_mode LIKE '%PIPES_AS_CONCAT%' AND @@sql_mode LIKE '%NO_ENGINE_SUBSTITUTION%' AND @@sql_mode LIKE '%STRICT_TRANS_TABLES%'", "1"},
		{"@@character_set_results", `"utf8mb4"`},
	})
	dsn, _ := server.open(t, func(cfg *config.Source) {
		credentials := url.UserPassword("root", rootPassword)
		*cfg = config.Source{Engine: server.engine, DSN: "mysql://" + credentials.String() + "@db.internal/app?ssl-mode=REQUIRED&timezone=%2B02:00&collation=utf8mb4_bin&charset=utf8mb4&statement-cache-capacity=0"}
	})
	dsn.WantGoldens(t, []sqltest.Golden{
		{"@@time_zone", `"+02:00"`}, {"@@collation_connection", `"utf8mb4_bin"`}, {"DATABASE()", `"app"`},
	})
	dsn.WantQuery(t, "SHOW STATUS LIKE 'Ssl_version'", `{"columns":["Variable_name","Value"],"rows":[["Ssl_version","TLSv1.3"]],"row_count":1,"truncated":false}`)
}

func testCredentials(t *testing.T, server target, db sqltest.Client) {
	password := strings.ReplaceAll(strings.ReplaceAll(sqltest.AwkwardPassword, `\`, `\\`), "'", "''")
	plugin := "caching_sha2_password BY"
	if server.engine == config.MariaDB {
		plugin = "mysql_native_password USING PASSWORD("
		db.MustExecute(t, "CREATE USER plain@'%' IDENTIFIED VIA "+plugin+"'"+password+"')")
	} else {
		db.MustExecute(t, "CREATE USER plain@'%' IDENTIFIED WITH "+plugin+" '"+password+"'")
	}
	withoutTLS := func(password string) sqltest.Client {
		client, _ := server.open(t, func(cfg *config.Source) {
			*cfg = config.Source{Engine: server.engine, DSN: "mysql://" + url.UserPassword("plain", password).String() + "@db.internal?sslmode=disabled"}
		})
		return client
	}
	if err := withoutTLS(sqltest.AwkwardPassword).Source.Ping(t.Context()); err != nil {
		t.Errorf("without TLS: %v", err)
	}
	err := withoutTLS("hunter2").Source.Ping(t.Context())
	sqltest.WantError(t, err, "connect to "+string(server.engine), "Access denied")
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error shows the password: %v", err)
	}
}

func testResults(t *testing.T, db sqltest.Client) {
	db.MustExecute(t, "CREATE TABLE nothing (id INT, name TEXT)", "CREATE TABLE digits (d INT)", "INSERT INTO digits VALUES (0),(1),(2),(3),(4),(5),(6),(7),(8),(9)")
	db.WantQuery(t, "SELECT * FROM nothing", `{"columns":["id","name"],"rows":[],"row_count":0,"truncated":false}`)
	db.WantQuery(t, "SELECT 1 AS a, 2 AS a;", `{"columns":["a","a"],"rows":[[1,2]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "SHOW DATABASES LIKE 'app'", `{"columns":["Database (app)"],"rows":[["app"]],"row_count":1,"truncated":false}`)
	for limit, want := range map[int]string{
		0: `"rows":[],"row_count":0,"truncated":true}`,
		2: `"rows":[[0],[1]],"row_count":2,"truncated":true}`,
		3: `"rows":[[0],[1],[2]],"row_count":3,"truncated":false}`,
	} {
		got, err := db.Query(t.Context(), "SELECT d FROM digits WHERE d < 3 ORDER BY d", limit)
		if err != nil || got != `{"columns":["d"],`+want {
			t.Errorf("limit %d = %s, %v", limit, got, err)
		}
	}
	_, err := db.Query(t.Context(), "SELECT * FROM missing_table", 1)
	sqltest.WantError(t, err, "statement", "missing_table")
	for _, sql := range []string{"SHOW CREATE TABLE digits", "SHOW GRANTS", "SHOW WARNINGS", "EXPLAIN SELECT * FROM digits"} {
		if _, err := db.Query(t.Context(), sql, 10); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

func testExecute(t *testing.T, db sqltest.Client) {
	for _, step := range []struct{ sql, want string }{
		{"CREATE TABLE written (id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, n INT)", `{"rows_affected":0,"last_insert_id":0}`},
		{"INSERT INTO written (n) VALUES (1), (1)", `{"rows_affected":2,"last_insert_id":1}`},
		{"UPDATE written SET n = 1", `{"rows_affected":2,"last_insert_id":0}`},
		{"SELECT * FROM written", `{"returned":{"columns":["id","n"],"rows":[[1,1],[2,1]],"row_count":2,"truncated":false},"rows_affected":2}`},
		{"WITH one AS (SELECT 1 AS n) SELECT * FROM one", `{"returned":{"columns":["n"],"rows":[[1]],"row_count":1,"truncated":false},"rows_affected":1}`},
		{"CHECKSUM TABLE nothing", `{"returned":{"columns":["Table","Checksum"],"rows":[["app.nothing",0]],"row_count":1,"truncated":false},"rows_affected":1}`},
		{"CREATE PROCEDURE touch() UPDATE written SET n = 2", `{"rows_affected":0,"last_insert_id":0}`},
		{"CALL touch()", `{"rows_affected":2}`},
		{"CREATE PROCEDURE show_written() SELECT n FROM written", `{"rows_affected":0,"last_insert_id":0}`},
		{"CALL show_written()", `{"returned":{"columns":["n"],"rows":[[2],[2]],"row_count":2,"truncated":false},"rows_affected":0}`},
		{"INSERT INTO written VALUES (18446744073709551614, 1)", `{"rows_affected":1,"last_insert_id":18446744073709551614}`},
		{"CREATE TRIGGER noop BEFORE INSERT ON written FOR EACH ROW SET NEW.n = NEW.n", `{"rows_affected":0,"last_insert_id":0}`},
	} {
		got, err := db.Execute(t.Context(), step.sql)
		if err != nil || got != step.want {
			t.Errorf("%s = %s, %v, want %s", step.sql, got, err, step.want)
		}
	}
	_, err := db.Execute(t.Context(), "DELETE FROM written; DELETE FROM written")
	sqltest.WantError(t, err, "syntax")
	_, err = db.Execute(t.Context(), "LOAD DATA LOCAL INFILE '/etc/passwd' INTO TABLE written")
	sqltest.WantError(t, err, "not registered")
	if err := db.Source.Ping(t.Context()); err != nil {
		t.Error(err)
	}
}

func testReturning(t *testing.T, db sqltest.Client) {
	for _, step := range []struct{ sql, want string }{
		{"CREATE TABLE returned (id INT AUTO_INCREMENT PRIMARY KEY, n INT)", `{"rows_affected":0,"last_insert_id":0}`},
		{"INSERT INTO returned (n) VALUES (1), (2) RETURNING *", `{"returned":{"columns":["id","n"],"rows":[[1,1],[2,2]],"row_count":2,"truncated":false},"rows_affected":2}`},
		{"DELETE FROM returned WHERE id = 9 RETURNING id", `{"returned":{"columns":["id"],"rows":[],"row_count":0,"truncated":false},"rows_affected":0}`},
	} {
		if got, err := db.Execute(t.Context(), step.sql); err != nil || got != step.want {
			t.Errorf("%s = %s, %v, want %s", step.sql, got, err, step.want)
		}
	}
	got, err := db.Execute(t.Context(), "INSERT INTO returned (n) SELECT seq FROM seq_1_to_20000 RETURNING id")
	if err != nil || !strings.HasSuffix(got, `"row_count":1000,"truncated":true},"rows_affected":20000}`) {
		t.Errorf("many rows: %.200s, %v", got, err)
	}
	db.WantQuery(t, "SELECT COUNT(*) AS n FROM returned", `{"columns":["n"],"rows":[[20002]],"row_count":1,"truncated":false}`)
}

func testReadOnly(t *testing.T, server target, db sqltest.Client) {
	db.MustExecute(
		t,
		"CREATE TABLE audit (id INT)",
		"CREATE FUNCTION note() RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN INSERT INTO audit VALUES (1); RETURN 1; END",
	)
	locked, _ := server.open(t, func(cfg *config.Source) { cfg.ReadOnly = true })
	_, err := locked.Query(t.Context(), "SELECT note()", 1)
	sqltest.WantError(t, err, "READ ONLY transaction")
	_, err = locked.Execute(t.Context(), "INSERT INTO audit VALUES (1)")
	sqltest.WantError(t, err, "READ ONLY transaction")
	db.WantGoldens(t, []sqltest.Golden{{"note()", "1"}, {"(SELECT COUNT(*) FROM audit)", "1"}})
}

func testSchema(t *testing.T, server target, db sqltest.Client) {
	db.MustExecute(t, "CREATE DATABASE `other``s`", "CREATE TABLE `other``s`.`a``b` (email VARCHAR(9) NOT NULL, n TEXT DEFAULT NULL)")
	db.WantSchema(t, "other`s", "", `{"engine":"`+string(server.engine)+`","tables":{"columns":["Tables_in_other`+"`"+`s"],"rows":[["a`+"`"+`b"]],"row_count":1,"truncated":false}}`)
	marked, _ := server.open(t, func(cfg *config.Source) {
		cfg.PII = &config.PIIRules{Columns: []string{"email"}, Mode: config.PIIRedact}
	})
	marked.WantSchema(t, "other`s", "a`b", `{"engine":"`+string(server.engine)+`","table":"a`+"`"+`b","columns":{"columns":["Field","Type","Null","Key","Default","Extra","pii"],`+
		`"rows":[["email","varchar(9)","NO","",null,"",true],["n","text","YES","",null,"",false]],"row_count":2,"truncated":false}}`)
	got, err := db.Schema(t.Context(), "", "")
	if err != nil || !strings.Contains(got, `"columns":["Tables_in_app"],"rows":[["audit"],["digits"]`) {
		t.Errorf("%s, %v", got, err)
	}
	_, err = db.Schema(t.Context(), "", "nope")
	sqltest.WantError(t, err, "nope")
}

func testStopping(t *testing.T, db sqltest.Client, dialer *sqltest.Dialer) {
	db.MustExecute(
		t,
		"CREATE TABLE big (id INT, filler CHAR(200))",
		"INSERT INTO big SELECT a.d + b.d * 10 + c.d * 100 + d.d * 1000 + e.d * 10000 + f.d * 100000, REPEAT('x', 200) FROM digits a, digits b, digits c, digits d, digits e, digits f",
	)
	idle := func() bool {
		got, err := db.Query(t.Context(), "SELECT COUNT(*) AS n FROM information_schema.processlist WHERE command NOT IN ('Sleep', 'Daemon') AND id <> CONNECTION_ID() AND user = 'root'", 1)
		return err == nil && strings.Contains(got, "[[0]]")
	}
	started := time.Now()
	got, err := db.Query(t.Context(), "SELECT * FROM big", 2)
	if err != nil || !strings.HasSuffix(got, `"row_count":2,"truncated":true}`) {
		t.Errorf("%.200s, %v", got, err)
	}
	if taken := time.Since(started); taken > time.Second {
		t.Errorf("two of a million rows took %s", taken)
	}
	sqltest.Eventually(t, idle)

	for _, slow := range []string{"SELECT SLEEP(60)", "SELECT COUNT(*) FROM digits a, digits b, digits c, digits d, digits e, digits f, digits g, digits h, digits i, digits j WHERE a.d + b.d + c.d + j.d = 1"} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		started = time.Now()
		if _, err := db.Query(ctx, slow, 1); err == nil || time.Since(started) > 2*time.Second {
			t.Errorf("cancelled query = %v after %s", err, time.Since(started))
		}
		started = time.Now()
		sqltest.Eventually(t, idle)
		if taken := time.Since(started); taken > 5*time.Second {
			t.Errorf("the server worked on for %s", taken)
		}
	}
	sqltest.Eventually(t, func() bool { return dialer.Open() <= 8 })
}

func testRestart(t *testing.T, server target, db sqltest.Client) {
	if err := db.Source.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	probe, _ := server.open(t, nil)
	server.Restart(t, probe.Source.Ping)
	db.WantGoldens(t, []sqltest.Golden{{"1", "1"}})
}
