//go:build integration

package postgres

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func open(t *testing.T, server *sqltest.Server, change func(*config.Source)) (sqltest.Client, *sqltest.Dialer) {
	t.Helper()
	cfg := config.Source{Engine: config.Postgres, Host: "db.internal", User: "postgres", Password: sqltest.AwkwardPassword, Database: "app"}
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

func readOnly(cfg *config.Source) { cfg.ReadOnly = true }

func TestIntegration(t *testing.T) {
	t.Parallel()
	server := sqltest.Start(t, sqltest.Image{
		Name: "postgres:17", Port: "5432", Memory: 768 << 20,
		Env:   map[string]string{"POSTGRES_PASSWORD": sqltest.AwkwardPassword, "POSTGRES_DB": "app"},
		Ready: "database system is ready to accept connections", Times: 2,
	})
	db, dialer := open(t, server, nil)
	db.MustExecute(
		t,
		"CREATE EXTENSION citext", "CREATE EXTENSION hstore",
		"CREATE TYPE mood AS ENUM ('sad', 'ok')", "CREATE TYPE pair AS (a int, b text)",
		"CREATE DOMAIN positive AS int CHECK (value > 0)", "CREATE DOMAIN tags AS text[]", "CREATE DOMAIN small AS positive",
	)
	t.Run("goldens", func(t *testing.T) { testGoldens(t, db) })
	t.Run("session", func(t *testing.T) { testSession(t, server) })
	t.Run("tls", func(t *testing.T) { testTLS(t, server, db) })
	t.Run("results", func(t *testing.T) { testResults(t, db) })
	t.Run("execute", func(t *testing.T) { testExecute(t, db) })
	t.Run("read only", func(t *testing.T) { testReadOnly(t, server, db) })
	t.Run("schema", func(t *testing.T) { testSchema(t, server, db) })
	t.Run("plans", func(t *testing.T) { testPlans(t, db) })
	t.Run("stopping", func(t *testing.T) { testStopping(t, db, dialer) })
	t.Run("concurrency", func(t *testing.T) { testConcurrency(t, db, dialer) })
	t.Run("idle", func(t *testing.T) { testIdle(t, server) })
	t.Run("restart", func(t *testing.T) { testRestart(t, server, db) })
}

func testGoldens(t *testing.T, db sqltest.Client) {
	goldens := []sqltest.Golden{
		{"true", "true"},
		{"false", "false"},
		{"(-32768)::int2", "-32768"},
		{"(-2147483648)::int4", "-2147483648"},
		{"9223372036854775807::int8", "9223372036854775807"},
		{"0.1::float4", "0.10000000149011612"},
		{"16777216::float4", "16777216.0"},
		{"0.1::float8", "0.1"},
		{"1::float8", "1.0"},
		{"1e300::float8", "1e+300"},
		{"'NaN'::float8", "null"},
		{"'-Infinity'::float4", "null"},
		{"12.50::numeric", `"12.50"`},
		{"'NaN'::numeric", `"NaN"`},
		{"'Infinity'::numeric", `"Infinity"`},
		{"123456789012345678901234567890123456789.5::numeric", `"123456789012345678901234567890123456789.5"`},
		{"'blåbær'::text", `"blåbær"`},
		{"'x'::varchar(10)", `"x"`},
		{"'ab'::char(4)", `"ab  "`},
		{"'n'::name", `"n"`},
		{`'a'::"char"`, `"a"`},
		{`'\xff00'::bytea`, `"0xff00"`},
		{`'\x6869'::bytea`, `"hi"`},
		{"''::bytea", `""`},
		{"'2026-01-02'::date", `"2026-01-02"`},
		{"'infinity'::date", `"infinity"`},
		{"'03:04:05.12'::time", `"03:04:05.120"`},
		{"'03:04:05.123456'::time", `"03:04:05.123456"`},
		{"'03:04:05+02'::timetz", `"03:04:05+02"`},
		{"'2026-01-02 03:04:05'::timestamp", `"2026-01-02 03:04:05"`},
		{"'2026-01-02 03:04:05.12'::timestamp", `"2026-01-02 03:04:05.120"`},
		{"'2026-01-02 03:04:05+02'::timestamptz", `"2026-01-02T01:04:05+00:00"`},
		{"'infinity'::timestamptz", `"infinity"`},
		{"'1 day 02:03:04'::interval", `"1 day 02:03:04"`},
		{"'123e4567-e89b-12d3-a456-426655440000'::uuid", `"123e4567-e89b-12d3-a456-426655440000"`},
		{`'{"b":1,"a":[1.5,null]}'::json`, `{"b":1,"a":[1.5,null]}`},
		{`'{"b":1,"a":[1.5,null]}'::jsonb`, `{"a":[1.5,null],"b":1}`},
		{`'"\ud800"'::json`, `"\"\\ud800\""`},
		{"'null'::jsonb", "null"},
		{"'<a/>'::xml", `"<a/>"`},
		{"'10.0.0.1/8'::inet", `"10.0.0.1/8"`},
		{"'10.0.0.0/8'::cidr", `"10.0.0.0/8"`},
		{"'08:00:2b:01:02:03'::macaddr", `"08:00:2b:01:02:03"`},
		{"12.5::money", `"$12.50"`},
		{"'(1,2)'::point", `"(1,2)"`},
		{"'((0,0),(1,1))'::box", `"(1,1),(0,0)"`},
		{"B'101'", `"101"`},
		{"'a b'::tsvector", `"'a' 'b'"`},
		{"'a & b'::tsquery", `"'a' & 'b'"`},
		{"'[1,5)'::int4range", `"[1,5)"`},
		{"'{[1,5),[7,8)}'::int4multirange", `"{[1,5),[7,8)}"`},
		{"'ok'::mood", `"ok"`},
		{"ROW(1, 'x y')::pair", `"(1,\"x y\")"`},
		{"3::positive", "3"},
		{"'{a,b}'::tags", `["a","b"]`},
		{"'A'::citext", `"A"`},
		{`'a=>1'::hstore`, `"\"a\"=>\"1\""`},
		{"'pg_class'::regclass", `"pg_class"`},
		{"1259::oid", `"1259"`},

		{"'{a,b}'::text[]", `["a","b"]`},
		{`'{a,NULL,"x,\"y"}'::text[]`, `["a",null,"x,\"y"]`},
		{"'{}'::int4[]", "[]"},
		{"'{1,2}'::int8[]", "[1,2]"},
		{"'{{1,2},{3,NULL}}'::int4[]", "[[1,2],[3,null]]"},
		{"'{t,f}'::bool[]", "[true,false]"},
		{"'{1.5,NaN}'::float8[]", "[1.5,null]"},
		{"'{12.50}'::numeric[]", `["12.50"]`},
		{"'{123e4567-e89b-12d3-a456-426655440000}'::uuid[]", `["123e4567-e89b-12d3-a456-426655440000"]`},
		{"ARRAY['2026-01-02 03:04:05+02'::timestamptz]", `["2026-01-02T01:04:05+00:00"]`},
		{`ARRAY['\xff'::bytea, '\x6869']`, `["0xff","hi"]`},
		{`ARRAY['{"a":1}'::jsonb]`, `[{"a":1}]`},
		{"'{sad,ok}'::mood[]", `["sad","ok"]`},
		{"ARRAY[ROW(1, 'x')::pair]", `["(1,x)"]`},
		{"ARRAY[3::small]", "[3]"},
		{"'{A}'::citext[]", `["A"]`},
		{"ARRAY['((0,0),(1,1))'::box, '((0,0),(2,2))']", `["(1,1),(0,0)","(2,2),(0,0)"]`},
	}
	db.WantGoldens(t, goldens)
	nulls, types := make([]string, len(goldens)), 0
	for _, name := range []string{
		"bool", "int2", "int4", "int8", "float4", "float8", "numeric", "text", "bytea", "date", "time", "timetz", "timestamp",
		"timestamptz", "interval", "uuid", "json", "jsonb", "inet", "money", "point", "bit(3)", "tsvector", "int4range",
		"mood", "pair", "positive", "tags", "citext", "text[]", "int4[]", "mood[]",
	} {
		nulls[types] = "NULL::" + name
		types++
	}
	got, err := db.Query(t.Context(), "SELECT "+strings.Join(nulls[:types], ", "), 1)
	if want := `"rows":[[` + strings.TrimSuffix(strings.Repeat("null,", types), ",") + `]]`; err != nil || !strings.Contains(got, want) {
		t.Errorf("NULLs = %s, %v", got, err)
	}
}

func setting(t *testing.T, db sqltest.Client, name, want string) {
	t.Helper()
	db.WantGoldens(t, []sqltest.Golden{{"current_setting('" + name + "')", `"` + want + `"`}})
}

func testSession(t *testing.T, server *sqltest.Server) {
	credentials := url.UserPassword("postgres", sqltest.AwkwardPassword)
	withDSN := func(query string) sqltest.Client {
		db, _ := open(t, server, func(cfg *config.Source) {
			*cfg = config.Source{Engine: config.Postgres, ReadOnly: true, DSN: "postgresql://" + credentials.String() + "@db.internal/app?" + query}
		})
		return db
	}
	db := withDSN("sslmode=prefer&application_name=ds+mcp&statement-cache-capacity=0&options[search_path]=a,%20b&options=-c%20work_mem=5MB")
	setting(t, db, "TimeZone", "UTC")
	setting(t, db, "application_name", "ds mcp")
	setting(t, db, "search_path", "a, b")
	setting(t, db, "work_mem", "5MB")
	setting(t, db, "default_transaction_read_only", "on")

	sqltest.WantError(t, withDSN("sslmode=require").Source.Ping(t.Context()), "connect to postgres", "TLS")
	wrong, _ := open(t, server, func(cfg *config.Source) { cfg.Password = "hunter2" })
	err := wrong.Source.Ping(t.Context())
	sqltest.WantError(t, err, "password authentication failed")
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error shows the password: %v", err)
	}
}

func testTLS(t *testing.T, server *sqltest.Server, db sqltest.Client) {
	const certificateFile = "/etc/ssl/certs/ssl-cert-snakeoil.pem"
	db.MustExecute(
		t,
		"ALTER SYSTEM SET ssl_cert_file = '"+certificateFile+"'", "ALTER SYSTEM SET ssl_key_file = '/etc/ssl/private/ssl-cert-snakeoil.key'",
		"ALTER SYSTEM SET ssl = on", "SELECT pg_reload_conf()",
	)
	quoted, err := db.Query(t.Context(), "SELECT pg_read_file('"+certificateFile+"')", 1)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Rows [][]string }
	if err := json.Unmarshal([]byte(quoted), &file, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	certificate := file.Rows[0][0]
	with := func(parameters url.Values) sqltest.Client {
		client, _ := open(t, server, func(cfg *config.Source) {
			*cfg = config.Source{Engine: config.Postgres, DSN: "postgres://" + url.UserPassword("postgres", sqltest.AwkwardPassword).String() + "@db.internal/app?" + parameters.Encode()}
		})
		return client
	}
	sqltest.Eventually(t, func() bool { return with(url.Values{"sslmode": {"require"}}).Source.Ping(t.Context()) == nil })
	for _, tc := range []struct {
		parameters url.Values
		encrypted  string
	}{
		{url.Values{"sslmode": {"disable"}}, "false"},
		{url.Values{}, "true"},
		{url.Values{"sslmode": {"require"}}, "true"},
		{url.Values{"sslmode": {"verify-ca"}, "sslrootcert": {certificate}}, "true"},
	} {
		with(tc.parameters).WantGoldens(t, []sqltest.Golden{{"(SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())", tc.encrypted}})
	}
	sqltest.WantError(t, with(url.Values{"sslmode": {"verify-ca"}}).Source.Ping(t.Context()), "unknown authority")
	sqltest.WantError(t, with(url.Values{"sslmode": {"verify-full"}, "sslrootcert": {certificate}}).Source.Ping(t.Context()), "db.internal")
	db.MustExecute(t, "ALTER SYSTEM SET ssl = off", "SELECT pg_reload_conf()")
}

func testResults(t *testing.T, db sqltest.Client) {
	db.MustExecute(t, "CREATE TABLE nothing (id int, name text)")
	db.WantQuery(t, "SELECT * FROM nothing", `{"columns":["id","name"],"rows":[],"row_count":0,"truncated":false}`)
	db.WantQuery(t, "SELECT 1 AS a, 2 AS a;", `{"columns":["a","a"],"rows":[[1,2]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "SHOW server_encoding", `{"columns":["server_encoding"],"rows":[["UTF8"]],"row_count":1,"truncated":false}`)
	db.WantQuery(t, "EXPLAIN (COSTS OFF) SELECT 1", `{"columns":["QUERY PLAN"],"rows":[["Result"]],"row_count":1,"truncated":false}`)
	for limit, want := range map[int]string{
		0: `"rows":[],"row_count":0,"truncated":true}`,
		2: `"rows":[[1],[2]],"row_count":2,"truncated":true}`,
		3: `"rows":[[1],[2],[3]],"row_count":3,"truncated":false}`,
	} {
		got, err := db.Query(t.Context(), "SELECT i FROM generate_series(1, 3) i", limit)
		if err != nil || got != `{"columns":["i"],`+want {
			t.Errorf("limit %d = %s, %v", limit, got, err)
		}
	}
	_, err := db.Query(t.Context(), "SELECT * FROM missing_table", 1)
	sqltest.WantError(t, err, "run the postgres statement", "missing_table")
	_, err = db.Query(t.Context(), "SELECT 1 / (i - 3) FROM generate_series(1, 5) i", 10)
	sqltest.WantError(t, err, "division by zero")
}

func testExecute(t *testing.T, db sqltest.Client) {
	for _, step := range []struct{ sql, want string }{
		{"CREATE TABLE written (id int)", `{"rows_affected":0}`},
		{"INSERT INTO written VALUES (1), (2)", `{"rows_affected":2}`},
		{"UPDATE written SET id = 3 RETURNING id", `{"returned":{"columns":["id"],"rows":[[3],[3]],"row_count":2,"truncated":false},"rows_affected":2}`},
		{"SELECT * FROM written", `{"returned":{"columns":["id"],"rows":[[3],[3]],"row_count":2,"truncated":false},"rows_affected":2}`},
		{"DELETE FROM written WHERE id = 9 RETURNING *", `{"returned":{"columns":["id"],"rows":[],"row_count":0,"truncated":false},"rows_affected":0}`},
		{"VACUUM written", `{"rows_affected":0}`},
		{"", `{"rows_affected":0}`},
	} {
		if got, err := db.Execute(t.Context(), step.sql); err != nil || got != step.want {
			t.Errorf("%q = %s, %v, want %s", step.sql, got, err, step.want)
		}
	}
	_, err := db.Execute(t.Context(), "DELETE FROM written; DELETE FROM written")
	sqltest.WantError(t, err, "multiple commands")
	for _, sql := range []string{"COPY written FROM STDIN", "COPY written TO STDOUT"} {
		_, err = db.Execute(t.Context(), sql)
		sqltest.WantError(t, err, "client connection")
	}
	got, err := db.Execute(t.Context(), "INSERT INTO written SELECT generate_series(1, 50000) RETURNING id")
	if err != nil || !strings.HasSuffix(got, `"row_count":1000,"truncated":true},"rows_affected":50000}`) {
		t.Errorf("many rows: %.200s, %v", got, err)
	}
	db.WantQuery(t, "SELECT count(*) AS n FROM written", `{"columns":["n"],"rows":[[50002]],"row_count":1,"truncated":false}`)
	_, err = db.Execute(t.Context(), "INSERT INTO written SELECT 1 / (i - 2000) FROM generate_series(1, 3000) i RETURNING id")
	sqltest.WantError(t, err, "division by zero")
}

func testReadOnly(t *testing.T, server *sqltest.Server, db sqltest.Client) {
	db.MustExecute(
		t,
		"CREATE SEQUENCE counter", "CREATE TABLE audit (id int)",
		"CREATE FUNCTION note() RETURNS int LANGUAGE sql AS 'INSERT INTO audit VALUES (1) RETURNING id'",
	)
	locked, _ := open(t, server, readOnly)
	for _, sql := range []string{"SELECT nextval('counter')", "SELECT note()"} {
		_, err := locked.Query(t.Context(), sql, 1)
		sqltest.WantError(t, err, "read-only transaction")
	}
	_, err := locked.Execute(t.Context(), "INSERT INTO audit VALUES (1)")
	sqltest.WantError(t, err, "read-only transaction")
	db.WantGoldens(t, []sqltest.Golden{{"nextval('counter')", "1"}, {"note()", "1"}, {"(SELECT count(*) FROM audit)", "1"}})
}

func described(rows string, count int) string {
	return fmt.Sprintf(`{"columns":["column_name","data_type","is_nullable","column_default"],"rows":[%s],"row_count":%d,"truncated":false}`, rows, count)
}

func testSchema(t *testing.T, server *sqltest.Server, db sqltest.Client) {
	db.MustExecute(
		t,
		"CREATE SCHEMA s2", "CREATE SCHEMA s3", `CREATE TABLE s2."it's" (a int)`,
		"CREATE TABLE u (email text)", "CREATE TABLE s2.u (other text)",
		"CREATE TABLE s2.w (a int)", "CREATE TABLE s3.w (b int)", "CREATE TABLE s3.only (c mood[])",
		`CREATE TABLE "s2.dotted" (d int)`, "CREATE VIEW seen AS SELECT 1 AS e",
	)
	db.WantSchema(t, "s2", "", `{"engine":"postgres","tables":{"columns":["table_schema","table_name"],"rows":[["s2","it's"],["s2","u"],["s2","w"]],"row_count":3,"truncated":false}}`)
	for _, tc := range []struct{ database, table, rows string }{
		{"", "u", `["email","text","YES",null]`},
		{"s2", "u", `["other","text","YES",null]`},
		{"", "s2.u", `["other","text","YES",null]`},
		{"", "public.u", `["email","text","YES",null]`},
		{"", "only", `["c","ARRAY","YES",null]`},
		{"", "s2.dotted", `["d","integer","YES",null]`},
		{"", "seen", `["e","integer","YES",null]`},
		{"s2", "it's", `["a","integer","YES",null]`},
	} {
		db.WantSchema(t, tc.database, tc.table, `{"engine":"postgres","table":"`+tc.table+`","columns":`+described(tc.rows, 1)+`}`)
	}
	_, err := db.Schema(t.Context(), "", "w")
	sqltest.WantError(t, err, `"w"`, "s2, s3")
	_, err = db.Schema(t.Context(), "", "nope")
	sqltest.WantError(t, err, `postgres has no table "nope"`)
	_, err = db.Schema(t.Context(), "s3", "u")
	sqltest.WantError(t, err, `no table "u" in the schema "s3"`)

	marked, _ := open(t, server, func(cfg *config.Source) {
		cfg.PII = &config.PIIRules{Columns: []string{"u.email"}, Mode: config.PIIRedact}
	})
	marked.WantSchema(t, "", "public.u", `{"engine":"postgres","table":"public.u","columns":{"columns":["column_name","data_type","is_nullable","column_default","pii"],"rows":[["email","text","YES",null,true]],"row_count":1,"truncated":false}}`)
}

func testPlans(t *testing.T, db sqltest.Client) {
	db.MustExecute(t, "DO $$ BEGIN FOR i IN 1..3000 LOOP EXECUTE format('CREATE TABLE many_%s (id int, a int, b text)', i); IF i % 500 = 0 THEN COMMIT; END IF; END LOOP; END $$", "ANALYZE pg_class", "ANALYZE pg_attribute", "ANALYZE pg_namespace")
	for query, arguments := range map[string][]string{findTable: {"'u'"}, findTableInSchema: {"'u'", "'s2'"}, describeTable: {"'public'", "'u'", "501"}} {
		for i, argument := range arguments {
			query = strings.ReplaceAll(query, fmt.Sprintf("$%d", i+1), argument)
		}
		plan, err := db.Query(t.Context(), "EXPLAIN (ANALYZE, BUFFERS) "+query, 100)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plan, "Seq Scan on pg_class") || strings.Contains(plan, "Seq Scan on pg_attribute") || !strings.Contains(plan, "pg_class_relname_nsp_index") {
			t.Errorf("%s\nplan %s", query, strings.ReplaceAll(plan, "],[", "\n"))
		}
	}
}

const activeStatements = "SELECT count(*) AS n FROM pg_stat_activity WHERE state = 'active' AND pid <> pg_backend_pid() AND backend_type = 'client backend'"

func idle(t *testing.T, db sqltest.Client) bool {
	got, err := db.Query(t.Context(), activeStatements, 1)
	return err == nil && strings.Contains(got, "[[0]]")
}

func testStopping(t *testing.T, db sqltest.Client, dialer *sqltest.Dialer) {
	db.MustExecute(t, "CREATE TABLE big AS SELECT i AS id, repeat('x', 500) AS filler FROM generate_series(1, 1000000) i")
	started := time.Now()
	got, err := db.Query(t.Context(), "SELECT * FROM big", 2)
	if err != nil || !strings.HasSuffix(got, `"row_count":2,"truncated":true}`) {
		t.Errorf("%.200s, %v", got, err)
	}
	if taken := time.Since(started); taken > time.Second {
		t.Errorf("two of a million rows took %s", taken)
	}
	sqltest.Eventually(t, func() bool { return idle(t, db) })

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	started = time.Now()
	if _, err := db.Query(ctx, "SELECT pg_sleep(60)", 1); err == nil || time.Since(started) > 2*time.Second {
		t.Errorf("cancelled query = %v after %s", err, time.Since(started))
	}
	started = time.Now()
	sqltest.Eventually(t, func() bool { return idle(t, db) })
	if taken := time.Since(started); taken > 5*time.Second {
		t.Errorf("the server worked on for %s", taken)
	}
	sqltest.Eventually(t, func() bool { return dialer.Open() <= 8 })
}

func testConcurrency(t *testing.T, db sqltest.Client, dialer *sqltest.Dialer) {
	db.MustExecute(t, "CREATE TYPE late AS ENUM ('x')")
	var calls sync.WaitGroup
	for range 40 {
		calls.Go(func() { db.WantGoldens(t, []sqltest.Golden{{"ARRAY['x'::late]", `["x"]`}}) })
	}
	calls.Wait()
	sqltest.Eventually(t, func() bool { return dialer.Open() <= 8 })
}

func testRestart(t *testing.T, server *sqltest.Server, db sqltest.Client) {
	probe, _ := open(t, server, nil)
	server.Restart(t, probe.Source.Ping)
	db.WantGoldens(t, []sqltest.Golden{{"1", "1"}})
}

func testIdle(t *testing.T, server *sqltest.Server) {
	client, dialer := open(t, server, nil)
	cfg := client.Source.(*Source).pool.Config()
	if cfg.MaxConnIdleTime != sql.IdleTimeout || cfg.MaxConns != sql.MaxConnections || cfg.MinConns != 0 || cfg.MinIdleConns != 0 || cfg.HealthCheckPeriod > time.Minute {
		t.Errorf("pool settings %+v", cfg)
	}
	cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 100*time.Millisecond, 50*time.Millisecond
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	sqltest.Eventually(t, func() bool { return dialer.Open() == 0 })
}
