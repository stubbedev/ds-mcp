//go:build parity

package parity

import (
	"fmt"
	"testing"
)

func TestMSSQL(t *testing.T) {
	t.Parallel()
	const password = "P@ss:w/rd#1"
	c := startContainer(t, image{
		name: imageMSSQL, port: portMSSQL, memory: 2048 * megabyte,
		env:   map[string]string{"ACCEPT_EULA": "Y", "MSSQL_SA_PASSWORD": password, "MSSQL_MEMORY_LIMIT_MB": "1024", "MSSQL_PID": "Developer"},
		ready: logged("Recovery is complete", 1),
	})
	address := func(host string, port int) object {
		return object{"dsn": fmt.Sprintf(
			"Server=tcp:%s,%d;User Id=sa;Password=%s;Database=tempdb;TrustServerCertificate=true", host, port, password,
		)}
	}
	dialect{
		kind:       engineMSSQL,
		connection: address(c.host, c.port),
		container:  c.GetContainerID(),
		viaDocker:  address("ignored", portMSSQL),
		contents: `{"engine":"mssql","tables":` + tabular(`["table_schema","table_name"]`,
			`[["dbo","empty_one"],["dbo","people"],["dbo","types"],["dbo","written"]]`, 4, false) + `}`,
		description: `{"engine":"mssql","table":"people","columns":` +
			tabular(`["column_name","data_type","is_nullable","column_default"]`,
				`[["id","int","YES",null],["email","varchar","YES",null],["note","varchar","YES",null]]`, 3, false) + `}`,
		writeResult:  `{"rows_affected":1}`,
		textType:     "VARCHAR(100)",
		columnsIssue: issueEmptyColumns,
		types: []columnType{
			{name: "bit", ddl: "BIT", literal: "1", want: "true"},
			{name: "tinyint", ddl: "TINYINT", literal: "255", want: "255"},
			{name: "smallint", ddl: "SMALLINT", literal: "-32768", want: "-32768"},
			{name: "int", ddl: "INT", literal: "-2147483648", want: "-2147483648"},
			{name: "bigint", ddl: "BIGINT", literal: "9223372036854775807", want: "9223372036854775807"},
			{name: "decimal", ddl: "DECIMAL(10,2)", literal: "12.50", want: `"12.50"`},
			{name: "decimal_negative", ddl: "DECIMAL(10,2)", literal: "-0.05", want: `"-0.05"`},
			{name: "decimal_wide", ddl: "DECIMAL(38,10)", literal: "1234567890123456789012345678.0123456789", want: `"1234567890123456789012345678.0123456789"`},
			{name: "money", ddl: "MONEY", literal: "12.5", want: "12.5"},
			{name: "smallmoney", ddl: "SMALLMONEY", literal: "12.5", want: "12.5"},
			{name: "real", ddl: "REAL", literal: "0.1", want: singleTenth},
			{name: "float", ddl: "FLOAT", literal: "0.1", want: "0.1"},
			{name: "char", ddl: "CHAR(4)", literal: "'ab'", want: `"ab  "`},
			{name: "varchar", ddl: "VARCHAR(20)", literal: "'x'", want: `"x"`},
			{name: "nvarchar", ddl: "NVARCHAR(20)", literal: "N'blåbær 🫐'", want: `"blåbær 🫐"`},
			{name: "nvarchar_max", ddl: "NVARCHAR(MAX)", literal: "N'x'", want: `"x"`},
			{name: "text", ddl: "TEXT", literal: "'x'", want: `"x"`},
			{name: "ntext", ddl: "NTEXT", literal: "N'x'", want: `"x"`},
			{name: "binary", ddl: "BINARY(2)", literal: "0xff00", want: `"0xff00"`},
			{name: "varbinary_text", ddl: "VARBINARY(10)", literal: "0x6869", want: `"hi"`},
			{name: "image", ddl: "IMAGE", literal: "0xff", want: `"0xff"`},
			{name: "date", ddl: "DATE", literal: "'2026-01-02'", want: `"2026-01-02"`},
			{name: "time", ddl: "TIME", literal: "'03:04:05.1234567'", want: `"03:04:05.123456700"`},
			{name: "time_whole", ddl: "TIME(0)", literal: "'03:04:05'", want: `"03:04:05"`},
			{name: "datetime", ddl: "DATETIME", literal: "'2026-01-02T03:04:05.123'", want: `"2026-01-02 03:04:05.123333333"`},
			{name: "smalldatetime", ddl: "SMALLDATETIME", literal: "'2026-01-02T03:04:00'", want: `"2026-01-02 03:04:00"`},
			{name: "datetime2", ddl: "DATETIME2", literal: "'2026-01-02T03:04:05.1234567'", want: `"2026-01-02 03:04:05.123456700"`},
			{name: "datetime2_whole", ddl: "DATETIME2", literal: "'2026-01-02T03:04:05'", want: `"2026-01-02 03:04:05"`},
			{name: "datetimeoffset", ddl: "DATETIMEOFFSET", literal: "'2026-01-02T03:04:05+02:00'", want: perImplementation(`"2026-01-01T23:04:05+00:00"`, `"2026-01-02T01:04:05+00:00"`)},
			{name: "uniqueidentifier", ddl: "UNIQUEIDENTIFIER", literal: "'123E4567-E89B-12D3-A456-426655440000'", want: `"123e4567-e89b-12d3-a456-426655440000"`},
			{name: "xml", ddl: "XML", literal: "'<a>1</a>'", want: `"<a>1</a>"`},
		},
		reads: []exchange{
			{name: "expressions", payload: "SELECT 1 AS i, 1.5 AS d, 'x' AS t, NULL AS n", want: tabular(`["i","d","t","n"]`, `[[1,"1.5","x",null]]`, 1, false)},
			{name: "the instant of a datetimeoffset", payload: "SELECT CONVERT(VARCHAR(19), SWITCHOFFSET(c_datetimeoffset, 0), 126) AS utc FROM types WHERE row_id = 1", want: cell("utc", `"2026-01-02T01:04:05"`)},
			{name: "TOP", payload: "SELECT TOP 1 id FROM people ORDER BY id DESC", want: cell("id", "2")},
			{name: "an unnamed column", payload: "SELECT 1", want: cell("", "1")},
		},
	}.run(t)
}
