package sqlguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type corpusCase struct {
	engine config.Engine
	sql    string
}

const everyEngine = "mysql,mariadb,postgres,sqlite,mssql,clickhouse"

func corpus(t testing.TB, name string) []corpusCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	for line := range strings.Lines(string(data)) {
		engines, sql, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " | ")
		if !ok {
			t.Fatalf("%s: malformed line %q", name, line)
		}
		if engines == "all" {
			engines = everyEngine
		}
		for engine := range strings.SplitSeq(engines, ",") {
			cases = append(cases, corpusCase{config.Engine(engine), strings.ReplaceAll(sql, `\n`, "\n")})
		}
	}
	return cases
}

func TestCorpusReadsAreAccepted(t *testing.T) {
	t.Parallel()
	for _, c := range corpus(t, "reads.txt") {
		if err := Inspect(c.engine, c.sql).ReadOnly(); err != nil {
			t.Errorf("%s: %s: %v", c.engine, c.sql, err)
		}
	}
}

func TestCorpusOfRefusedStatements(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"writes.txt", "unsupported_reads.txt"} {
		for _, c := range corpus(t, name) {
			if err := Inspect(c.engine, c.sql).ReadOnly(); err == nil {
				t.Errorf("%s: %s: accepted", c.engine, c.sql)
			}
		}
	}
}
