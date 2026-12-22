//go:build !race

package sqlite

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

const (
	benchRows       = 1000
	maxAllocsPerRow = 9

	selectRows = `"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000) ` +
		`SELECT i, 'a short text' AS name, i * 1.5 AS price, x'ff00' AS raw, NULL AS gone FROM n"`
)

func openBench(tb testing.TB) *Source {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "bench.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		tb.Fatal(err)
	}
	s, err := New(config.Source{Engine: config.SQLite, Path: path}, new(sqltest.Dialer))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = s.Close() })
	return s
}

func readRowsOnce(tb testing.TB, s *Source) {
	tb.Helper()
	out := result.New(nil)
	defer out.Release()
	request := source.Request{Query: jsontext.Value(selectRows), Limit: benchRows}
	if err := s.Query(tb.Context(), request, out); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkRows(b *testing.B) {
	s := openBench(b)
	b.ReportAllocs()
	for b.Loop() {
		readRowsOnce(b, s)
	}
}

func TestRowAllocations(t *testing.T) {
	s := openBench(t)
	if perRow := testing.AllocsPerRun(20, func() { readRowsOnce(t, s) }) / benchRows; perRow > maxAllocsPerRow {
		t.Errorf("a row takes %v allocations, want at most %d", perRow, maxAllocsPerRow)
	}
}
