//go:build parity

package parity

import (
	"maps"
	"net/http"
	"testing"
)

const issueReservedAlias = 43

// guarded lists payloads by whether query may send them; no server is needed, a trap shows whether one was called.
type guarded struct {
	engine  string
	reads   []any
	writes  []any
	bypass  []any
	issue   int
	connect object
}

func guardCases() []guarded {
	mysqlReads := []any{
		"SELECT * FROM t WHERE id = 1", "SELECT a FROM t UNION SELECT b FROM u", "SHOW TABLES", "SHOW DATABASES", "SHOW FULL PROCESSLIST",
		"DESCRIBE t", "EXPLAIN SELECT 1", "WITH x AS (SELECT 1) SELECT * FROM x", "SELECT 1 /* INTO OUTFILE */", "SELECT ' INTO OUTFILE ' AS x",
	}
	mysqlWrites := []any{
		"INSERT INTO t VALUES (1)", "UPDATE t SET a = 1", "DELETE FROM t", "DROP TABLE t", "CREATE TABLE t (id INT)", "TRUNCATE TABLE t",
		"REPLACE INTO t VALUES (1)", "WITH c AS (SELECT 1) DELETE FROM t", "SELECT 1; DROP TABLE t", "SELECT 1; SELECT 2", "FLUSH PRIVILEGES WAT", "",
		"SELECT 1 INTO OUTFILE '/tmp/x'", "SELECT 1 /*! INTO OUTFILE '/tmp/x' */", "SELECT 1 /*!50000 INTO OUTFILE '/tmp/x' */",
		"EXPLAIN DELETE FROM t", "SET GLOBAL x = 1", "CALL p()",
	}
	search := func(engine string) guarded {
		return guarded{
			engine: engine,
			reads: []any{
				rest(http.MethodGet, "/idx/_search", nil), rest("get", "/_cat/indices", nil), rest(http.MethodHead, "/idx", nil), rest(http.MethodPost, "/idx/_search?size=1", nil),
				rest(http.MethodPost, "/_search/scroll", nil), rest(http.MethodPost, "/a,b/_msearch", nil), rest(http.MethodPost, "/logs/_eql/search", nil), rest(http.MethodPost, "/_render/template", nil),
			},
			writes: []any{
				rest(http.MethodPost, "/idx/_doc", nil), rest(http.MethodPost, "/idx/_bulk", nil), rest(http.MethodPost, "/idx/_update_by_query", nil), rest(http.MethodPost, "/_reindex", nil),
				rest(http.MethodPut, "/idx/_doc/1", nil), rest(http.MethodDelete, "/idx", nil), rest(http.MethodPatch, "/idx/_search", nil), rest(http.MethodPost, "/idx", nil),
				rest(http.MethodPost, "/my_search/_doc", nil), rest(http.MethodPost, "/logs/_eql/frobnicate", nil), rest(http.MethodPost, "/_eql", nil), rest(http.MethodPost, "/idx/_frobnicate", nil),
				rest(http.MethodPost, "/idx/_search/../_doc", nil), rest(http.MethodPost, "/_search/../_bulk", nil), rest(http.MethodPost, "/idx/_search/%2e%2e/_doc", nil),
				rest(http.MethodPost, "/_scripts/painless/_execute", nil), rest("FROB", "/idx/_search", nil),
			},
		}
	}
	return []guarded{
		{engine: engineMySQL, reads: mysqlReads, writes: mysqlWrites},
		{
			engine: engineMariaDB, reads: mysqlReads, writes: mysqlWrites, issue: issueExecutableComment,
			bypass: []any{
				"SELECT 'written' /*M! INTO OUTFILE '/tmp/proof' */", "SELECT 'written' /*M!100100 INTO OUTFILE '/tmp/proof' */",
				"SELECT 'written' /*M!100100INTO OUTFILE '/tmp/proof' */",
			},
		},
		{
			engine: enginePostgres,
			reads:  []any{"SELECT * FROM t LIMIT 5", "EXPLAIN ANALYZE SELECT 1", "SHOW server_version", "VALUES (1)"},
			writes: []any{
				"WITH c AS (SELECT 1) UPDATE t SET a = 1", "WITH c AS (SELECT 1) INSERT INTO t SELECT * FROM c",
				"WITH c AS (DELETE FROM x RETURNING *) SELECT * FROM c", "WITH c AS (INSERT INTO x VALUES (1) RETURNING *) SELECT * FROM c",
				"EXPLAIN ANALYZE DELETE FROM t", "EXPLAIN (ANALYZE) UPDATE t SET a = 1", "SELECT a INTO newt FROM t UNION SELECT b FROM u",
				"ALTER TABLE t ADD COLUMN c INT", "COPY t TO '/tmp/x'", "DO $$ BEGIN END $$", "SET default_transaction_read_only = off",
			},
		},
		{
			engine: engineMSSQL,
			reads:  []any{"SELECT TOP 10 * FROM t", "SELECT * FROM t x", "SELECT * FROM t [SHUTDOWN]"},
			writes: []any{
				"SELECT a INTO newt FROM t UNION SELECT b FROM u", "SHUTDOWN", "EXEC sp_who", "SELECT 1; SHUTDOWN", "MERGE t USING u ON 1 = 1 WHEN MATCHED THEN DELETE;",
			},
			bypass: []any{"SELECT * FROM t SHUTDOWN", "SELECT * FROM t CHECKPOINT", "SELECT * FROM t RECONFIGURE", "SELECT 1 SHUTDOWN"},
			issue:  issueReservedAlias,
		},
		{
			engine: engineClickHouse,
			reads:  []any{"SELECT * FROM t FINAL", "SHOW TABLES", "DESCRIBE TABLE t"},
			writes: []any{"INSERT INTO t VALUES (1)", "DROP TABLE t", "ALTER TABLE t DELETE WHERE 1", "SYSTEM SHUTDOWN", "OPTIMIZE TABLE t", "SELECT 1 INTO OUTFILE 'x'"},
		},
		{
			engine: engineRedis,
			reads:  []any{raw(`["get","k"]`), raw(`["CONFIG","GET","*"]`), raw(`["memory","usage","k"]`), raw(`["SORT_RO","k"]`), raw(`["GEOSEARCH","k","FROMLONLAT","1","1","BYRADIUS","1","km"]`)},
			writes: []any{
				raw(`["SET","k","v"]`), raw(`["DEL","k"]`), raw(`["FLUSHALL"]`), raw(`["EVAL","return 1","0"]`), raw(`["SUBSCRIBE","c"]`), raw(`["SORT","k","STORE","d"]`),
				raw(`["PFCOUNT","k"]`), raw(`["GETDEL","k"]`), raw(`["BITFIELD","k"]`), raw(`["SELECT","1"]`), raw(`["CONFIG","SET","requirepass","x"]`), raw(`["CONFIG","REWRITE"]`),
				raw(`["CONFIG"]`), raw(`["MEMORY","PURGE"]`), raw(`["SINTERSTORE","d","k"]`), raw(`["SHUTDOWN"]`),
			},
		},
		{
			engine:  engineMongoDB,
			connect: object{"default_database": "app"},
			reads:   []any{raw(`{"find":"t","filter":{}}`), raw(`{"aggregate":"t","pipeline":[{"$unionWith":{"coll":"y","pipeline":[{"$match":{"a":1}}]}}]}`)},
			writes: []any{
				raw(`{"insert":"t","documents":[]}`), raw(`{"update":"t"}`), raw(`{"delete":"t"}`), raw(`{"drop":"t"}`), raw(`{"createIndexes":"t"}`), raw(`{"findAndModify":"t"}`),
				raw(`{"aggregate":"t","pipeline":[{"$out":"d"}]}`), raw(`{"aggregate":"t","pipeline":"nope"}`),
				raw(`{"aggregate":"t","pipeline":[{"$facet":{"a":[{"$merge":"v"}]}}]}`), raw(`{"aggregate":"t","pipeline":[{"$lookup":{"from":"y","pipeline":[{"$out":"v"}],"as":"j"}}]}`),
			},
		},
		search(engineElasticsearch),
		search(engineOpenSearch),
		{
			engine: engineQdrant,
			reads: []any{
				rest(http.MethodGet, "/collections", nil), rest(http.MethodPost, "/collections/c/points/search", nil), rest(http.MethodPost, "/collections/c/points", nil),
				rest(http.MethodPost, "/collections/c/points/query?x=1", nil), rest(http.MethodPost, "/collections/c/points/search/batch", nil),
			},
			writes: []any{
				rest(http.MethodPut, "/collections/c", nil), rest(http.MethodPost, "/collections/c/points/delete", nil), rest(http.MethodPost, "/collections/c/points/payload", nil),
				rest(http.MethodPost, "/collections/c/index", nil), rest(http.MethodDelete, "/collections/c", nil), rest(http.MethodPost, "/collections/search/points/payload", nil),
				rest(http.MethodPost, "/collections/query/points/delete", nil), rest(http.MethodPost, "/collections/c/points/search/../payload", nil),
				rest(http.MethodPost, "/collections/c/points/query/%2e%2e/payload", nil), rest(http.MethodPost, "/collections/c/points/frobnicate", nil),
			},
		},
	}
}

func TestReadGuard(t *testing.T) {
	t.Parallel()
	for _, g := range guardCases() {
		t.Run(g.engine, func(t *testing.T) {
			t.Parallel()
			trap := startTrap(t)
			source := object{"engine": g.engine, "host": loopback, "port": trap.port(), "connect_timeout_seconds": 1}
			maps.Copy(source, g.connect)
			s := startConfigured(t, sources(object{sourceWritable: source}))
			dials := func(payload any) (int64, error) {
				before := trap.accepted.Load()
				err := s.refuse(toolQuery, onSource(sourceWritable, payload))
				return trap.accepted.Load() - before, err
			}
			refused := func(payload any) check {
				return check{name: "refuses " + label(payload), run: func() error {
					n, err := dials(payload)
					if err != nil {
						return err
					}
					if n != 0 {
						return mismatchf("the guard let it through to the server")
					}
					return nil
				}}
			}
			for _, payload := range g.writes {
				runChecks(t, refused(payload))
			}
			for _, payload := range g.bypass {
				runChecks(t, refused(payload).forIssue(g.issue))
			}
			for _, payload := range g.reads {
				runChecks(t, check{name: "allows " + label(payload), run: func() error {
					n, err := dials(payload)
					if err != nil {
						return err
					}
					if n == 0 {
						return mismatchf("the guard refused a read")
					}
					return nil
				}})
			}
		})
	}
}

func label(payload any) string {
	if sql, ok := payload.(string); ok {
		return sql
	}
	text, err := encode(payload)
	if err != nil {
		panic(err)
	}
	return string(text)
}
