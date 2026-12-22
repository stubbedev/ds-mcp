//go:build parity

package parity

import (
	"strings"
	"testing"
)

func TestPostgres(t *testing.T) {
	t.Parallel()
	c := startContainer(t, image{
		name: imagePostgres, port: portPostgres, memory: 512 * megabyte, tmpfs: "/var/lib/postgresql/data",
		env:   map[string]string{"POSTGRES_PASSWORD": rootPassword, "POSTGRES_DB": databaseName},
		ready: logged("database system is ready to accept connections", 2),
	})
	undecodable := func(name, ddl, literal, want string) columnType {
		return columnType{name: name, ddl: ddl, literal: literal, want: want, issue: issuePostgresType}
	}
	s := dialect{
		kind: enginePostgres,
		connection: object{
			"host": c.host, "port": c.port, "user": "postgres", "password": rootPassword, "database": databaseName,
		},
		container: c.GetContainerID(),
		prepare: []string{
			"CREATE TYPE mood AS ENUM ('sad', 'ok')", "CREATE SEQUENCE counter", "CREATE SCHEMA s2",
			"CREATE TABLE twin (email TEXT)", "CREATE TABLE s2.twin (other TEXT)",
		},
		contents: `{"engine":"postgres","tables":` + tabular(`["table_schema","table_name"]`,
			`[["public","empty_one"],["public","people"],["public","twin"],["public","types"],["public","written"],["s2","twin"]]`, 6, false) + `}`,
		description: `{"engine":"postgres","table":"people","columns":` +
			tabular(`["column_name","data_type","is_nullable","column_default"]`,
				`[["id","integer","YES",null],["email","character varying","YES",null],["note","character varying","YES",null]]`, 3, false) + `}`,
		writeResult:  `{"rows_affected":1}`,
		textType:     "VARCHAR(100)",
		columnsIssue: issueEmptyColumns,
		types: []columnType{
			{name: "bool", ddl: "BOOL", literal: "true", want: "true"},
			{name: "int2", ddl: "INT2", literal: "-32768", want: "-32768"},
			{name: "int4", ddl: "INT4", literal: "-2147483648", want: "-2147483648"},
			{name: "int8", ddl: "INT8", literal: "9223372036854775807", want: "9223372036854775807"},
			{name: "float4", ddl: "FLOAT4", literal: "0.1", want: singleTenth},
			{name: "float8", ddl: "FLOAT8", literal: "0.1", want: "0.1"},
			{name: "float8_nan", ddl: "FLOAT8", literal: "'NaN'", want: "null"},
			{name: "numeric", ddl: "NUMERIC", literal: "12.50", want: `"12.50"`},
			{name: "numeric_nan", ddl: "NUMERIC", literal: "'NaN'", want: `"NaN"`, issue: issuePostgresType},
			undecodable("numeric_large", "NUMERIC", "123456789012345678901234567890123456789.5", `"123456789012345678901234567890123456789.5"`),
			{name: "text", ddl: "TEXT", literal: "'blåbær'", want: `"blåbær"`},
			{name: "varchar", ddl: "VARCHAR(10)", literal: "'x'", want: `"x"`},
			{name: "char", ddl: "CHAR(4)", literal: "'ab'", want: `"ab  "`},
			{name: "name", ddl: "NAME", literal: "'n'", want: `"n"`},
			{name: "bytea", ddl: "BYTEA", literal: `'\xff00'`, want: `"0xff00"`},
			{name: "bytea_text", ddl: "BYTEA", literal: `'\x6869'`, want: `"hi"`},
			{name: "date", ddl: "DATE", literal: "'2026-01-02'", want: `"2026-01-02"`},
			{name: "time", ddl: "TIME", literal: "'03:04:05.123456'", want: `"03:04:05.123456"`},
			{name: "timestamp", ddl: "TIMESTAMP", literal: "'2026-01-02 03:04:05'", want: `"2026-01-02 03:04:05"`},
			{name: "timestamp_fraction", ddl: "TIMESTAMP", literal: "'2026-01-02 03:04:05.120'", want: `"2026-01-02 03:04:05.120"`},
			{name: "timestamptz", ddl: "TIMESTAMPTZ", literal: "'2026-01-02 03:04:05+02'", want: `"2026-01-02T01:04:05+00:00"`},
			{name: "uuid", ddl: "UUID", literal: "'123e4567-e89b-12d3-a456-426655440000'", want: `"123e4567-e89b-12d3-a456-426655440000"`},
			{name: "json", ddl: "JSON", literal: `'{"b":1,"a":[1.5,null]}'`, want: `{"b":1,"a":[1.5,null]}`},
			{name: "jsonb", ddl: "JSONB", literal: `'{"b":1,"a":[1.5,null]}'`, want: `{"b":1,"a":[1.5,null]}`},
			{name: "text_array", ddl: "TEXT[]", literal: "'{a,b}'", want: `["a","b"]`},
			{name: "int8_array", ddl: "INT8[]", literal: "'{1,2}'", want: "[1,2]"},
			undecodable("text_array_null", "TEXT[]", "'{a,NULL}'", `["a",null]`),
			undecodable("enum", "MOOD", "'ok'", `"ok"`),
			undecodable("enum_array", "MOOD[]", "'{sad,ok}'", `["sad","ok"]`),
			undecodable("interval", "INTERVAL", "'1 day 02:03:04'", `"1 day 02:03:04"`),
			undecodable("inet", "INET", "'10.0.0.1/8'", `"10.0.0.1/8"`),
			undecodable("cidr", "CIDR", "'10.0.0.0/8'", `"10.0.0.0/8"`),
			undecodable("int4_array", "INT4[]", "'{1,2}'", "[1,2]"),
			undecodable("bool_array", "BOOL[]", "'{t,f}'", "[true,false]"),
			undecodable("float8_array", "FLOAT8[]", "'{1.5}'", "[1.5]"),
			undecodable("uuid_array", "UUID[]", "'{123e4567-e89b-12d3-a456-426655440000}'", `["123e4567-e89b-12d3-a456-426655440000"]`),
			undecodable("timetz", "TIMETZ", "'03:04:05+02'", `"03:04:05+02"`),
			undecodable("tsvector", "TSVECTOR", "'a b'", `"'a' 'b'"`),
			undecodable("macaddr", "MACADDR", "'08:00:2b:01:02:03'", `"08:00:2b:01:02:03"`),
			undecodable("money", "MONEY", "12.5", `"$12.50"`),
			undecodable("point", "POINT", "'(1,2)'", `"(1,2)"`),
			undecodable("bit", "BIT(3)", "B'101'", `"101"`),
			undecodable("int4range", "INT4RANGE", "'[1,5)'", `"[1,5)"`),
		},
		reads: []exchange{
			{name: "expressions", payload: "SELECT 1 AS i, 1.5 AS d, 'x' AS t, NULL AS n, 1 = 1 AS yes, count(*) AS c", want: tabular(`["i","d","t","n","yes","c"]`, `[[1,"1.5","x",null,true,1]]`, 1, false)},
			{name: "SHOW", payload: "SHOW server_encoding", want: cell("server_encoding", `"UTF8"`)},
			{name: "two columns of one name", payload: "SELECT 1 AS a, 2 AS a", want: tabular(`["a","a"]`, "[[1,2]]", 1, false)},
		},
	}.run(t)
	runChecks(
		t,
		s.expects("schema lists one schema", toolSchema, object{"source": sourceWritable, "database": "s2"},
			`{"engine":"postgres","tables":`+tabular(`["table_schema","table_name"]`, `[["s2","twin"]]`, 1, false)+`}`),
		s.expects("schema describes the table of one schema", toolSchema, object{"source": sourceWritable, "database": "s2", "table": "twin"},
			`{"engine":"postgres","table":"twin","columns":`+
				tabular(`["column_name","data_type","is_nullable","column_default"]`, `[["other","text","YES",null]]`, 1, false)+`}`),
		check{name: "schema does not mix tables of the same name", issue: issueEmptyColumns, run: func() error {
			return describesOneTable(s)
		}},
		s.conceals("pii in a server error", toolQuery, onSource(sourceRedact, "SELECT email::int FROM people WHERE id = 1"), "a@b.co").forIssue(issueErrorPII),
		s.refuses("a readonly source refuses a writing function", toolQuery, onSource(sourceReadonly, "SELECT setval('counter', 5)")),
	)
}

// describesOneTable accepts one table's columns, or an answer that names both schemas.
func describesOneTable(s *session) error {
	answer, err := s.call(toolSchema, object{"source": sourceWritable, "table": "twin"})
	if err != nil {
		return err
	}
	mixed := strings.Contains(answer.text, `"other"`) && strings.Contains(answer.text, `"email"`)
	named := strings.Contains(answer.text, "public") && strings.Contains(answer.text, "s2")
	if mixed || (answer.isError && !named) {
		return mismatchf("schema of an ambiguous table answered %s", answer.text)
	}
	return nil
}
