//go:build !race

package result

import (
	"strings"
	"testing"
)

const (
	benchRows       = 100
	oversizedChars  = MaxCellChars + 1
	maxTableAllocs  = 1
	maxCappedAllocs = 14
)

func finishTable(tb testing.TB, store *Store) {
	e := New(nil)
	defer e.Release()
	e.BeginTable(benchColumns)
	for range benchRows {
		writeRow(e)
	}
	e.EndTable(false)
	if _, err := e.Finish(store); err != nil {
		tb.Fatal(err)
	}
}

func finishOversized(tb testing.TB, store *Store, cell string) {
	e := New(nil)
	defer e.Release()
	e.BeginTable(benchColumns[:1])
	e.BeginRow()
	e.String(cell)
	e.EndRow()
	e.EndTable(false)
	if _, err := e.Finish(store); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkTable(b *testing.B) {
	store := NewStore()
	b.ReportAllocs()
	for b.Loop() {
		finishTable(b, store)
	}
}

func BenchmarkOversizedCell(b *testing.B) {
	store, cell := NewStore(), strings.Repeat("x", oversizedChars)
	b.ReportAllocs()
	for b.Loop() {
		finishOversized(b, store, cell)
	}
}

func TestResultAllocations(t *testing.T) {
	store, cell := NewStore(), strings.Repeat("x", oversizedChars)
	if allocs := testing.AllocsPerRun(1000, func() { finishTable(t, store) }); allocs > maxTableAllocs {
		t.Errorf("a table takes %v allocations, want at most %d", allocs, maxTableAllocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() { finishOversized(t, store, cell) }); allocs > maxCappedAllocs {
		t.Errorf("a capped result takes %v allocations, want at most %d", allocs, maxCappedAllocs)
	}
}
