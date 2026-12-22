//go:build !race

package sqlguard

import (
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const typicalRead = "WITH recent AS (SELECT o.customer_id, SUM(o.total) AS spent FROM shop.orders o " +
	"WHERE o.placed_at >= '2026-01-01' AND o.state IN ('paid', 'sent') GROUP BY o.customer_id) " +
	"SELECT c.id, c.name, r.spent FROM customers c JOIN recent r ON r.customer_id = c.id " +
	"LEFT JOIN addresses a ON a.customer_id = c.id AND a.kind = 'home' " +
	"WHERE c.country = 'DK' ORDER BY r.spent DESC LIMIT 50"

var benchStatements = []struct {
	name, sql string
	maxAllocs float64
}{
	{"small", "SELECT id FROM users WHERE id = 1", 32},
	{"typical", typicalRead, 250},
	{"large", "SELECT id FROM users WHERE id IN (1" + strings.Repeat(", 9912831", 5000) + ")", 11_000},
}

func BenchmarkInspect(b *testing.B) {
	for _, engine := range []config.Engine{config.Postgres, config.MySQL, config.SQLite} {
		for _, s := range benchStatements {
			b.Run(string(engine)+"/"+s.name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(s.sql)))
				for b.Loop() {
					if err := Inspect(engine, s.sql).ReadOnly(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestInspectAllocations(t *testing.T) {
	for _, s := range benchStatements {
		if allocs := testing.AllocsPerRun(20, func() { Inspect(config.MySQL, s.sql) }); allocs > s.maxAllocs {
			t.Errorf("%s: %v allocations, want at most %v", s.name, allocs, s.maxAllocs)
		}
	}
}
