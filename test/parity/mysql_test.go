//go:build parity

package parity

import (
	"fmt"
	"testing"
)

const (
	issueExecutableComment = 30

	rootPassword = "p@ss:w/rd#1"
	databaseName = "app"
)

func mysqlDialect(kind, intType string, c runningContainer) dialect {
	return dialect{
		kind: kind,
		connection: object{
			"host": c.host, "port": c.port, "user": "root", "password": rootPassword, "database": databaseName,
		},
		container: c.GetContainerID(),
		contents: `{"engine":"` + kind + `","tables":` +
			tabular(`["Tables_in_app"]`, `[["empty_one"],["people"],["types"],["written"]]`, 4, false) + `}`,
		description: `{"engine":"` + kind + `","table":"people","columns":` +
			tabular(`["Field","Type","Null","Key","Default","Extra"]`,
				`[["id","`+intType+`","YES","",null,""],["email","varchar(100)","YES","",null,""],["note","varchar(100)","YES","",null,""]]`, 3, false) + `}`,
		writeResult:  `{"rows_affected":1,"last_insert_id":0}`,
		textType:     "VARCHAR(100)",
		columnsIssue: issueEmptyColumns,
		types: []columnType{
			{name: "bool", ddl: "BOOL", literal: "TRUE", want: "1"},
			{name: "tinyint", ddl: "TINYINT", literal: "-128", want: "-128"},
			{name: "tinyint_unsigned", ddl: "TINYINT UNSIGNED", literal: "255", want: "255"},
			{name: "smallint", ddl: "SMALLINT", literal: "-32768", want: "-32768"},
			{name: "mediumint", ddl: "MEDIUMINT", literal: "8388607", want: "8388607"},
			{name: "int", ddl: "INT", literal: "-2147483648", want: "-2147483648"},
			{name: "bigint", ddl: "BIGINT", literal: "-9223372036854775808", want: "-9223372036854775808"},
			{name: "bigint_unsigned", ddl: "BIGINT UNSIGNED", literal: "18446744073709551615", want: "18446744073709551615"},
			{name: "decimal", ddl: "DECIMAL(10,2)", literal: "12.50", want: `"12.50"`},
			{name: "decimal_wide", ddl: "DECIMAL(65,30)", literal: "12345678901234567890123456789012345.123456789012345678901234567891", want: perImplementation(`"<undecodable: DECIMAL>"`, `"12345678901234567890123456789012345.123456789012345678901234567891"`)},
			{name: "float", ddl: "FLOAT", literal: "0.1", want: singleTenth},
			{name: "double", ddl: "DOUBLE", literal: "0.1", want: "0.1"},
			{name: "bit", ddl: "BIT(8)", literal: "b'101'", want: "5"},
			{name: "bit1", ddl: "BIT(1)", literal: "b'1'", want: "1"},
			{name: "char", ddl: "CHAR(5)", literal: "'ab'", want: `"ab"`},
			{name: "varchar", ddl: "VARCHAR(20) CHARACTER SET utf8mb4", literal: "'blåbær 🫐'", want: `"blåbær 🫐"`},
			{name: "text", ddl: "TEXT", literal: "'long'", want: `"long"`},
			{name: "binary", ddl: "BINARY(2)", literal: "x'ff00'", want: `"0xff00"`},
			{name: "varbinary_text", ddl: "VARBINARY(10)", literal: "'hi'", want: `"hi"`},
			{name: "blob", ddl: "BLOB", literal: "x'fffe'", want: `"0xfffe"`},
			{name: "date", ddl: "DATE", literal: "'2026-01-02'", want: `"2026-01-02"`},
			{name: "time", ddl: "TIME", literal: "'03:04:05'", want: `"03:04:05"`},
			{name: "time_fraction", ddl: "TIME(6)", literal: "'03:04:05.123456'", want: `"03:04:05.123456"`},
			{name: "time_negative", ddl: "TIME", literal: "'-100:00:01'", want: perImplementation(`"<undecodable: TIME>"`, `"-100:00:01"`)},
			{name: "datetime", ddl: "DATETIME", literal: "'2026-01-02 03:04:05'", want: `"2026-01-02T03:04:05+00:00"`},
			{name: "datetime_fraction", ddl: "DATETIME(6)", literal: "'2026-01-02 03:04:05.123456'", want: `"2026-01-02T03:04:05.123456+00:00"`},
			{name: "datetime_millis", ddl: "DATETIME(2)", literal: "'2026-01-02 03:04:05.12'", want: `"2026-01-02T03:04:05.120+00:00"`},
			{name: "timestamp", ddl: "TIMESTAMP NULL", literal: "'2026-01-02 03:04:05'", want: `"2026-01-02T03:04:05+00:00"`},
			{name: "year", ddl: "YEAR", literal: "2026", want: "2026"},
			{name: "enum", ddl: "ENUM('a','b')", literal: "'b'", want: `"b"`},
			{name: "set", ddl: "SET('a','b')", literal: "'a,b'", want: `"a,b"`},
		},
		reads: []exchange{
			{name: "expressions", payload: "SELECT 1 AS i, 1.5 AS d, 1e0 AS f, 'x' AS t, NULL AS n, 1 = 1 AS yes, SUM(1) AS s", want: tabular(`["i","d","f","t","n","yes","s"]`, `[[1,"1.5",1,"x",null,1,"1"]]`, 1, false)},
			{name: "SHOW TABLES", payload: "SHOW TABLES LIKE 'people'", want: cell("Tables_in_app (people)", `"people"`)},
			{name: "DESCRIBE", payload: "DESCRIBE written", want: tabular(`["Field","Type","Null","Key","Default","Extra"]`, `[["id","`+intType+`","YES","",null,""]]`, 1, false)},
			{name: "SHOW DATABASES", payload: "SHOW DATABASES LIKE 'app'", want: cell("Database (app)", `"app"`)},
		},
	}
}

func mysqlImage(name, envPrefix, distribution string) image {
	return image{
		name: name, port: portMySQL, memory: 1024 * megabyte, tmpfs: "/var/lib/mysql",
		env:   map[string]string{envPrefix + "_ROOT_PASSWORD": rootPassword, envPrefix + "_DATABASE": databaseName},
		cmd:   []string{"--innodb-buffer-pool-size=64M", "--performance-schema=OFF"},
		ready: logged(fmt.Sprintf("port: %d  %s", portMySQL, distribution), 1),
	}
}

func TestMySQL(t *testing.T) {
	t.Parallel()
	c := startContainer(t, mysqlImage(imageMySQL, "MYSQL", "MySQL Community Server"))
	d := mysqlDialect(engineMySQL, "int", c)
	d.types = append(d.types, columnType{name: "json", ddl: "JSON", literal: `'{"a":[1,2.5,null]}'`, want: `{"a":[1,2.5,null]}`})
	d.run(t)
}

func TestMariaDB(t *testing.T) {
	t.Parallel()
	c := startContainer(t, mysqlImage(imageMariaDB, "MARIADB", "mariadb.org binary distribution"))
	d := mysqlDialect(engineMariaDB, "int(11)", c)
	d.types = append(
		d.types,
		columnType{name: "json", ddl: "JSON", literal: `'{"a":[1,2.5,null]}'`, want: `"{\"a\":[1,2.5,null]}"`},
		columnType{name: "uuid", ddl: "UUID", literal: "'123e4567-e89b-12d3-a456-426655440000'", want: `"123e4567-e89b-12d3-a456-426655440000"`},
		columnType{name: "inet6", ddl: "INET6", literal: "'2001:db8::1'", want: `"2001:db8::1"`},
	)
	s := d.run(t)
	runChecks(t, check{
		name:  "an executable comment cannot write a file through a readonly source",
		issue: issueExecutableComment,
		run: func() error {
			if _, err := s.call(toolQuery, onSource(sourceReadonly, "SELECT 'written' /*M! INTO OUTFILE '/tmp/proof' */")); err != nil {
				return err
			}
			if c.exec(t, "test", "-e", "/tmp/proof") == 0 {
				return mismatchf("the query wrote /tmp/proof on the server")
			}
			return nil
		},
	})
}
