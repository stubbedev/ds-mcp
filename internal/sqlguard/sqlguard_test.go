package sqlguard

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ajitpratap0/GoSQLX/pkg/sql/ast"
	"github.com/ajitpratap0/GoSQLX/pkg/sql/parser"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestTextTheServerMayReadDifferentlyIsRefused(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		engine config.Engine
		sql    string
		reason string
	}{
		"nul byte":                       {config.SQLite, "SELECT 1\x00; DROP TABLE t", "NUL"},
		"nul byte in a string":           {config.SQLite, "SELECT 'a\x00b'", "NUL"},
		"invalid utf-8":                  {config.MySQL, "SELECT '\xbf\x27'", "UTF-8"},
		"carriage return ends a comment": {config.Postgres, "SELECT 1 -- a\rINTO x", "control character"},
		"line separator in a comment":    {config.MSSQL, "SELECT 1 -- a\u2028DROP TABLE t", "control character"},
		"vertical tab":                   {config.MySQL, "SELECT 1\vFROM t", "unexpected character"},
		"no-break space":                 {config.MSSQL, "SELECT 1\u00a0DROP TABLE t", "unexpected character"},
		"byte order mark":                {config.Postgres, "\ufeffSELECT 1", "unexpected character"},
		"curly quotes":                   {config.ClickHouse, "SELECT \u2018a\u2019", "unexpected character"},
		"fullwidth keyword":              {config.MSSQL, "SELECT 1 \uff24\uff32\uff2f\uff30 TABLE t", "unexpected character"},
		"letter that folds to ascii":     {config.Postgres, "SELECT 1 a\u017f", "unexpected character"},
		"nested comment":                 {config.Postgres, "SELECT 1 /* /* */ */", "nested comments"},
		"overlapping comment marks":      {config.SQLite, "SELECT 1 /*/ */", "nested comments"},
		"unterminated comment":           {config.SQLite, "SELECT 1 /* a", "unterminated"},
		"unterminated name":              {config.MySQL, "SELECT `a", "unterminated"},
		"unterminated dollar string":     {config.Postgres, "SELECT $a$ b $$", "unterminated"},
		"string after an escape string":  {config.Postgres, "SELECT E'a'\n'b'", "directly after"},
		"unicode escapes":                {config.Postgres, `SELECT U&"a"`, "U&"},
		"hash comment":                   {config.ClickHouse, "SELECT 1 # a", "unexpected character"},
		"name glued to a number":         {config.MSSQL, "SELECT 1x", "directly after the number"},
		"executable comment":             {config.MySQL, "SELECT 1 /*! + 1 */", "runs the contents"},
		"versioned executable comment":   {config.MariaDB, "SELECT 1 /*!50000 + 1 */", "runs the contents"},
		"MariaDB comment":                {config.MariaDB, "SELECT 1 /*M! + 1 */", "runs the contents"},
		"MariaDB comment, mysql source":  {config.MySQL, "SELECT 1 /*M!100100 + 1 */", "runs the contents"},
		"brackets on MariaDB":            {config.MariaDB, "SELECT 1 [a]", "unexpected character"},
		"no SQL engine":                  {config.Redis, "SELECT 1", "does not take SQL"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := Inspect(test.engine, test.sql).ReadOnly()
			if err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("got %v, want a refusal mentioning %q", err, test.reason)
			}
		})
	}
}

func TestUninspectedReportIsRefused(t *testing.T) {
	t.Parallel()
	if (Report{}).ReadOnly() == nil {
		t.Error("the zero report passes as a read")
	}
}

func TestReservedWordAsAliasIsRefusedOnSQLServer(t *testing.T) {
	t.Parallel()
	for reserved := range grammars[config.MSSQL].refusedWords {
		for _, sql := range []string{"SELECT * FROM t " + reserved, "SELECT 1 " + strings.ToLower(reserved), "SELECT 1 AS " + reserved} {
			if Inspect(config.MSSQL, sql).ReadOnly() == nil {
				t.Errorf("accepted %s", sql)
			}
		}
		if err := Inspect(config.MSSQL, "SELECT * FROM t ["+reserved+"]").ReadOnly(); err != nil {
			t.Errorf("quoted alias %s: %v", reserved, err)
		}
	}
}

func TestTables(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		engine config.Engine
		sql    string
		want   []string
	}{
		"schema prefix dropped": {config.Postgres, "SELECT u.email FROM public.users u JOIN orders o ON o.uid = u.id", []string{"orders", "users"}},
		"three joined tables":   {config.MySQL, "SELECT 1 FROM a JOIN b ON a.i = b.i JOIN c ON c.i = b.i", []string{"a", "b", "c"}},
		"subqueries":            {config.SQLite, "SELECT (SELECT 1 FROM a) FROM b WHERE x IN (SELECT y FROM c)", []string{"a", "b", "c"}},
		"common table":          {config.Postgres, "WITH x AS (SELECT * FROM a) SELECT 1 FROM b", []string{"a", "b"}},
		"set operation":         {config.MSSQL, "SELECT 1 FROM a UNION ALL SELECT 1 FROM dbo.b", []string{"a", "b"}},
		"quoted names":          {config.MSSQL, "SELECT * FROM [db].[dbo].[Order.Details]", []string{"Order.Details"}},
		"backquoted names":      {config.MySQL, "SELECT * FROM `my db`.`a``b`", []string{"a`b"}},
		"placeholder lookalike": {config.Postgres, `SELECT * FROM quoted_name_0, "a b"`, []string{"a b", "quoted_name_0"}},
		"keyword as a name":     {config.Postgres, `SELECT * FROM app."order"`, []string{"order"}},
		"case preserved":        {config.Postgres, `SELECT * FROM "Users"`, []string{"Users"}},
		"named twice":           {config.Postgres, "SELECT 1 FROM a x JOIN a y ON x.i = y.i", []string{"a"}},
		"table statement":       {config.Postgres, "TABLE app.users", []string{"users"}},
		"explained table":       {config.MySQL, "EXPLAIN TABLE users", []string{"users"}},
		"insert returning":      {config.Postgres, "INSERT INTO app.users (a) VALUES (1) RETURNING *", []string{"users"}},
		"update returning":      {config.Postgres, "UPDATE users SET a = 1 FROM b RETURNING *", []string{"b", "users"}},
		"delete returning":      {config.MariaDB, "DELETE FROM users WHERE a = 1 RETURNING *", []string{"users"}},
		"several statements":    {config.MSSQL, "SELECT * FROM a; SELECT * FROM b", []string{"a", "b"}},
		"executable comment":    {config.MariaDB, "SELECT * /*! , 1 */ FROM a", []string{"a"}},
		"no tables":             {config.MySQL, "SELECT 1", nil},
		"unparseable":           {config.MySQL, "FLUSH PRIVILEGES WAT", nil},
		"unterminated":          {config.MySQL, "SELECT * FROM a WHERE x = 'y", nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := Inspect(test.engine, test.sql).Tables(); !slices.Equal(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestConcurrentInspectionsDoNotMixUp(t *testing.T) {
	t.Parallel()
	const workers = 64
	reads, writes := corpus(t, "reads.txt"), corpus(t, "writes.txt")
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			for at := worker; at < len(reads); at += workers / 8 {
				c := reads[at]
				if err := Inspect(c.engine, c.sql).ReadOnly(); err != nil {
					t.Errorf("%s: %s: %v", c.engine, c.sql, err)
				}
				own := "SELECT 1 FROM table_" + strings.Repeat("x", worker)
				if got := Inspect(c.engine, own).Tables(); len(got) != 1 || !strings.HasSuffix(own, got[0]) {
					t.Errorf("%s: tables %q", own, got)
				}
				c = writes[at%len(writes)]
				if Inspect(c.engine, c.sql).ReadOnly() == nil {
					t.Errorf("%s: %s: accepted", c.engine, c.sql)
				}
			}
		})
	}
	group.Wait()
}

func FuzzInspect(f *testing.F) {
	engines := []config.Engine{config.MySQL, config.MariaDB, config.Postgres, config.SQLite, config.MSSQL, config.ClickHouse}
	for _, name := range []string{"reads.txt", "writes.txt"} {
		for _, c := range corpus(f, name) {
			f.Add(uint8(slices.Index(engines, c.engine)), c.sql)
		}
	}
	f.Fuzz(func(t *testing.T, choice uint8, sql string) {
		engine := engines[int(choice)%len(engines)]
		if Inspect(engine, sql).ReadOnly() != nil {
			return
		}
		tree, err := parser.ParseWithDialect(sql, grammars[engine].dialect)
		if err != nil {
			return
		}
		defer ast.ReleaseAST(tree)
		if len(tree.Statements) != 1 {
			t.Fatalf("%s: accepted %d statements: %q", engine, len(tree.Statements), sql)
		}
		ast.Inspect(tree.Statements[0], func(node ast.Node) bool {
			switch node.(type) {
			case *ast.SelectInto, *ast.InsertStatement, *ast.UpdateStatement, *ast.DeleteStatement, *ast.MergeStatement,
				*ast.DropStatement, *ast.CreateTableStatement, *ast.TruncateStatement, *ast.TransactionStatement, *ast.SetStatement:
				t.Fatalf("%s: accepted %T: %q", engine, node, sql)
			}
			return true
		})
	})
}
