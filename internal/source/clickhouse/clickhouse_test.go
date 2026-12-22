package clickhouse

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

const awkwardPassword = `p@ss:w/rd%41#1? &='"\ø`

const oneRow = `{"meta":[{"name":"one","type":"UInt8"}],"data":[[1]],"rows":1}`

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func connect(t *testing.T, cfg config.Source, target string) (sqltest.Client, *sqltest.Dialer) {
	t.Helper()
	cfg.Engine = config.ClickHouse
	dialer := &sqltest.Dialer{Target: func() string { return target }}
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

func stub(t *testing.T, handler http.HandlerFunc) sqltest.Client {
	t.Helper()
	db, _ := connect(t, config.Source{SSH: &config.SSH{}}, serve(t, handler).Listener.Addr().String())
	return db
}

func answering(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestRequests(t *testing.T) {
	t.Parallel()
	requests := make(chan *http.Request, 1)
	bodies := make(chan string, 1)
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- r
		bodies <- string(body)
		_, _ = io.WriteString(w, oneRow)
	})
	for _, test := range []struct {
		name                  string
		cfg                   config.Source
		dialed, path          string
		user, password        string
		database, readOnly    string
		executeReadOnly, more string
	}{
		{name: "defaults", dialed: "127.0.0.1:8123", path: "/", readOnly: "2"},
		{name: "fields", cfg: config.Source{Host: "db.internal", Port: 81, User: "me", Password: awkwardPassword, Database: "a&b"}, dialed: "db.internal:81", path: "/", user: "me", password: awkwardPassword, database: "a&b", readOnly: "2"},
		{name: "dsn", cfg: config.Source{DSN: "http://u:p%40@db.internal/pre%2Ffix/?database=d&max_threads=4"}, dialed: "db.internal:8123", path: "/pre%2Ffix/", user: "u", password: "p@", database: "d", readOnly: "2", more: "4"},
		{name: "dsn parameters", cfg: config.Source{DSN: "http://db.internal:9/?user=u&password=100%"}, dialed: "db.internal:9", path: "/", user: "u", password: "100%", readOnly: "2"},
		{name: "password only", cfg: config.Source{Password: "p"}, dialed: "127.0.0.1:8123", path: "/", user: "default", password: "p", readOnly: "2"},
		{name: "read only", cfg: config.Source{ReadOnly: true}, dialed: "127.0.0.1:8123", path: "/", readOnly: "2", executeReadOnly: "2"},
		{name: "dsn opens writes", cfg: config.Source{DSN: "http://h/?readonly=0", ReadOnly: true}, dialed: "h:8123", path: "/", readOnly: "2", executeReadOnly: "2"},
		{name: "stricter dsn", cfg: config.Source{DSN: "http://h/?readonly=1"}, dialed: "h:8123", path: "/", readOnly: "1", executeReadOnly: "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.cfg.SSH = &config.SSH{}
			db, dialer := connect(t, test.cfg, server.Listener.Addr().String())
			check := func(statement, readOnly string, settings map[string]string) {
				t.Helper()
				r, body := <-requests, <-bodies
				query := r.URL.Query()
				got := []string{r.URL.EscapedPath(), r.Header.Get("X-ClickHouse-User"), r.Header.Get("X-ClickHouse-Key"), query.Get("database"), query.Get("max_threads"), query.Get("readonly"), body}
				want := []string{test.path, test.user, test.password, test.database, test.more, readOnly, statement}
				if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
					t.Errorf("\n got %q\nwant %q", got, want)
				}
				for name, value := range settings {
					if query.Get(name) != value {
						t.Errorf("%s = %q, want %q", name, query.Get(name), value)
					}
				}
				if query.Has("user") || query.Has("password") || r.Header.Get("X-Idempotency-Key") != "" {
					t.Errorf("the login or the marker was sent: %s", r.URL)
				}
			}
			for _, statement := range []string{"SELECT 1 AS one -- note", "SELECT 1 AS one; ", "SELECT 'FORMAT' AS format /* FORMAT CSV */"} {
				if _, err := db.Query(t.Context(), statement, 5); err != nil {
					t.Fatal(err)
				}
				check(statement, test.readOnly, map[string]string{"default_format": "JSONCompact", "max_result_rows": "6", "result_overflow_mode": "break"})
			}
			const write = "INSERT INTO t FORMAT CSV 1\n"
			if _, err := db.Execute(t.Context(), write); err != nil {
				t.Fatal(err)
			}
			check(write, test.executeReadOnly, map[string]string{"default_format": "Null", "wait_end_of_query": "1", "max_result_rows": ""})
			if got := dialer.Asked()[0]; got != "tcp "+test.dialed {
				t.Errorf("dialed %s, want %s", got, test.dialed)
			}
		})
	}
}

func TestResponses(t *testing.T) {
	t.Parallel()
	const head = `{"meta":[{"name":"a","type":"X"}],"data":[`
	const exception = `Code: 395. DB::Exception: \"boom\" (SOME)`
	for _, test := range []struct {
		name, body, want string
		status           int
		refused          []string
	}{
		{name: "empty", body: head + `],"rows":0,"statistics":{"elapsed":1}}`, want: `{"columns":["a"],"rows":[],"row_count":0,"truncated":false}`},
		{name: "past the limit", body: head + `[1],[2],[3],[4`, want: `{"columns":["a"],"rows":[[1],[2]],"row_count":2,"truncated":true}`},
		{name: "wide numbers", body: head + `[170141183460469231731687303715884105727],[{"x":[-9223372036854775808,12345678901234567890.12,1.50],"say \"1234567890123456789012":"1234567890123456789012\\"}]]}`, want: `{"columns":["a"],"rows":[["170141183460469231731687303715884105727"],[{"x":[-9223372036854775808,"12345678901234567890.12",1.5],"say \"1234567890123456789012":"1234567890123456789012\\"}]],"row_count":2,"truncated":false}`},
		{name: "a repeated key", body: head + `[{"a":1,"a":2}]]}`, want: `{"columns":["a"],"rows":[[{"a":2}]],"row_count":1,"truncated":false}`},
		{name: "a refusal in JSON", status: 500, body: `{"meta":[],"data":[],"rows":0,"exception":"` + exception + `"}`, refused: []string{`run the clickhouse statement: Code: 395. DB::Exception: "boom"`}},
		{name: "a refusal in text", status: 404, body: "Code: 60. DB::Exception: Unknown table\n", refused: []string{"clickhouse 404 Not Found: Code: 60."}},
		{name: "an exception after rows", body: head + `[1]],"rows":1,"exception":"` + exception + `"}`, refused: []string{`"boom"`}},
		{name: "an exception in the stream", body: head + "[1],[\"abc\r\n__exception__\r\ntag\r\nCode: 395. DB::Exception: boom\r\n30 tag\r\n__exception__\r\n", refused: []string{"statement: Code: 395. DB::Exception: boom"}},
		{name: "an exception glued to the rows", body: head + `[1],` + "Code: 241. DB::Exception: too much memory", refused: []string{"Code: 241. DB::Exception: too much memory"}},
		{name: "cut off", body: head + `[1],`, refused: []string{"unexpected EOF"}},
		{name: "cut off before the end", body: head + `[1]]`, refused: []string{"unexpected EOF"}},
		{name: "a page of a proxy", body: `<html>`, refused: []string{"read the response"}},
		{name: "nothing", refused: []string{"read the response"}},
		{name: "no rows", body: `{}`, refused: []string{"no rows"}},
		{name: "too large", body: head + `["` + strings.Repeat("x", 33<<20) + `"]]}`, refused: []string{"32 MiB", "LIMIT"}},
	} {
		if test.status == 0 {
			test.status = http.StatusOK
		}
		got, err := stub(t, answering(test.status, test.body)).Query(t.Context(), "SELECT 1", 2)
		if test.refused != nil {
			t.Log(test.name)
			sqltest.WantError(t, err, test.refused...)
			continue
		}
		if err != nil || got != test.want {
			t.Errorf("%s:\n got %s, %v\nwant %s", test.name, got, err, test.want)
		}
	}
	for name, body := range map[string]string{
		"cut off":   head + `["private Code: 1. DB::Exception: x`,
		"too large": head + `["private Code: 1. DB::Exception: ` + strings.Repeat("x", 33<<20) + `"]]}`,
	} {
		if _, err := stub(t, answering(http.StatusOK, body)).Query(t.Context(), "SELECT 1", 2); err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "DB::") {
			t.Errorf("%s: the error shows data or is missing: %.200v", name, err)
		}
	}
	foreign := stub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-ClickHouse-Format", "CSV")
		_, _ = io.WriteString(w, "1\n")
	})
	_, err := foreign.Query(t.Context(), "SELECT 1 FORMAT CSV", 1)
	sqltest.WantError(t, err, "format CSV", "FORMAT clause")
}

func TestRefusedBeforeConnecting(t *testing.T) {
	t.Parallel()
	db, dialer := connect(t, config.Source{}, "")
	for _, sql := range []string{"INSERT INTO t VALUES (1)", "SELECT 1; SELECT 2", "SELECT 1 SETTINGS readonly = 0", "SELECT 1 INTO OUTFILE 'x'"} {
		_, err := db.Query(t.Context(), sql, 1)
		sqltest.WantError(t, err, "read-only")
	}
	if asked := dialer.Asked(); asked != nil {
		t.Errorf("connected to %v", asked)
	}
}

func TestNewHidesTheDSN(t *testing.T) {
	t.Parallel()
	for _, dsn := range []string{"clickhouse://u:hunter2@h", "http://u:hunter2@h:x", "http://u:hunter2%@h"} {
		_, err := New(config.Source{Engine: config.ClickHouse, DSN: dsn}, &sqltest.Dialer{}, slog.New(slog.DiscardHandler))
		sqltest.WantError(t, err, "clickhouse dsn")
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
}

func TestRowsArriveAsAStream(t *testing.T) {
	t.Parallel()
	gone := make(chan struct{})
	db := stub(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"meta":[{"name":"a"}],"data":[[1],[2]`)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		close(gone)
	})
	got, err := db.Query(t.Context(), "SELECT 1", 1)
	if err != nil || got != `{"columns":["a"],"rows":[[1]],"row_count":1,"truncated":true}` {
		t.Errorf("got %s, %v", got, err)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("the query goes on")
	}
}

func TestCancelledWriteIsKilled(t *testing.T) {
	t.Parallel()
	started, killed := make(chan string, 1), make(chan string, 1)
	db := stub(t, func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(body), "KILL") {
			killed <- string(body)
			return
		}
		started <- r.URL.Query().Get("query_id")
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := db.Execute(ctx, "INSERT INTO t SELECT 1")
		done <- err
	}()
	id := <-started
	cancel()
	sqltest.WantError(t, <-done, "canceled")
	if got, want := <-killed, "KILL QUERY WHERE query_id = '"+id+"' ASYNC"; got != want || id == "" {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSchemaStatements(t *testing.T) {
	t.Parallel()
	seen := make(chan string, 1)
	db := stub(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen <- r.URL.Query().Get("database") + ": " + string(body)
		_, _ = io.WriteString(w, `{"meta":[{"name":"name"},{"name":"type"}],"data":[["email","String"],["id","Int8"]]}`)
	})
	db.PII = &config.PIIRules{Columns: []string{"email"}, Mode: config.PIIRedact}
	db.WantSchema(t, "d b", "a`\\b", `{"engine":"clickhouse","table":"a`+"`"+`\\b","columns":{"columns":["name","type","pii"],"rows":[["email","String",true],["id","Int8",false]],"row_count":2,"truncated":false}}`)
	if got, want := <-seen, "d b: DESCRIBE TABLE `a\\`\\\\b`"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
