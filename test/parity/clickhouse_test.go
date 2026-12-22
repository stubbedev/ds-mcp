//go:build parity

package parity

import (
	"testing"
)

func TestClickHouse(t *testing.T) {
	t.Parallel()
	t.Run("stub", testClickHouseStub)
	c := startContainer(t, image{
		name: imageClickHouse, port: portClickHouse, memory: 1536 * megabyte,
		env:   map[string]string{"CLICKHOUSE_USER": "tester", "CLICKHOUSE_PASSWORD": rootPassword, "CLICKHOUSE_DB": databaseName},
		ready: healthy("/ping", portClickHouse),
	})
	nullable := func(name, inner, literal, want string) columnType {
		return columnType{name: name, ddl: "Nullable(" + inner + ")", literal: literal, want: want}
	}
	s := dialect{
		kind: engineClickHouse,
		connection: object{
			"host": c.host, "port": c.port, "user": "tester", "password": rootPassword, "database": databaseName,
		},
		container:   c.GetContainerID(),
		tableSuffix: " ENGINE = Memory",
		textType:    "Nullable(VARCHAR(100))",
		contents: `{"engine":"clickhouse","tables":` +
			tabular(`["name"]`, `[["empty_one"],["people"],["types"],["written"]]`, 4, false) + `}`,
		description: `{"engine":"clickhouse","table":"people","columns":` +
			tabular(`["name","type","default_type","default_expression","comment","codec_expression","ttl_expression"]`,
				`[["id","Int32","","","","",""],["email","Nullable(String)","","","","",""],["note","Nullable(String)","","","","",""]]`, 3, false) + `}`,
		writeResult: `{"rows_affected":0}`,
		types: []columnType{
			nullable("bool", "Bool", "true", "true"),
			nullable("int8", "Int8", "-128", "-128"),
			nullable("int64", "Int64", "-9223372036854775808", "-9223372036854775808"),
			nullable("uint64", "UInt64", "18446744073709551615", "18446744073709551615"),
			nullable("int128", "Int128", "-5", "-5"),
			nullable("float32", "Float32", "0.1", "0.1"),
			nullable("float64", "Float64", "0.1", "0.1"),
			nullable("float64_nan", "Float64", "nan", "null"),
			nullable("decimal", "Decimal(10,2)", "12.50", "12.5"),
			nullable("string", "String", "'blåbær'", `"blåbær"`),
			nullable("fixed_string", "FixedString(4)", "'ab'", `"ab\u0000\u0000"`),
			nullable("date", "Date", "'2026-01-02'", `"2026-01-02"`),
			nullable("datetime", "DateTime('UTC')", "'2026-01-02 03:04:05'", `"2026-01-02 03:04:05"`),
			nullable("datetime64", "DateTime64(3,'UTC')", "'2026-01-02 03:04:05.120'", `"2026-01-02 03:04:05.120"`),
			nullable("uuid", "UUID", "'123e4567-e89b-12d3-a456-426655440000'", `"123e4567-e89b-12d3-a456-426655440000"`),
			nullable("enum", "Enum8('a' = 1, 'b' = 2)", "'b'", `"b"`),
			nullable("ipv4", "IPv4", "'10.0.0.1'", `"10.0.0.1"`),
		},
		reads: []exchange{
			{name: "nested values", payload: "SELECT [1,2] AS a, map('k', 1) AS m, (1, 'x') AS t, toUInt64(1) AS u", want: tabular(`["a","m","t","u"]`, `[[[1,2],{"k":1},[1,"x"],1]]`, 1, false)},
			{name: "SHOW TABLES", payload: "SHOW TABLES", want: tabular(`["name"]`, `[["empty_one"],["people"],["types"],["written"]]`, 4, false)},
			{name: "a trailing comment", payload: "SELECT 1 AS one -- note", want: cell("one", "1"), issue: issueClickHouse},
			{name: "a semicolon before a space", payload: "SELECT 1 AS one; ", want: cell("one", "1"), issue: issueClickHouse},
		},
	}.run(t)
	runChecks(t, s.refuses("a readonly source refuses a writing setting", toolQuery, onSource(sourceReadonly, "SELECT 1 SETTINGS readonly = 0")))
}

// testClickHouseStub sees the SQL as the server does: a comment or semicolon at the end must reach it as written.
func testClickHouseStub(t *testing.T) {
	server := startStub(t, answering(contentJSON, `{"meta":[{"name":"one","type":"UInt8"}],"data":[[1]],"rows":1}`))
	s := startConfigured(t, sources(object{sourceWritable: object{"engine": engineClickHouse, "dsn": server.URL}}))
	for _, sql := range []string{"SELECT 1 AS one -- note", "SELECT 1 AS one; "} {
		runChecks(t, check{name: "sends " + sql, issue: issueClickHouse, run: func() error {
			if err := s.expect(toolQuery, onSource(sourceWritable, sql), cell("one", "1")); err != nil {
				return err
			}
			request, err := server.last()
			if err != nil {
				return err
			}
			if request.body != sql {
				return mismatchf("the server received %q, want %q", request.body, sql)
			}
			return nil
		}})
	}
}
