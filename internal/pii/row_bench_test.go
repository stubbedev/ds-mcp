//go:build !race

package pii

import (
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

var people = []string{"id", "email", "note", "score"}

func writePerson(out *result.Encoder, note string) {
	out.BeginRow()
	out.Int(42)
	out.String(email)
	out.String(note)
	out.Float(1.5)
	out.EndRow()
}

var notes = []struct {
	name, text string
	maxAllocs  float64
}{
	{"clean", "a note about widget 42", 0},
	{"with a phone number", "call " + phone + " after noon", 3},
}

func BenchmarkRedactedRow(b *testing.B) {
	for _, mode := range []config.PIIMode{config.PIIRedact, config.PIIHash, config.PIIDrop} {
		for _, note := range notes {
			b.Run(string(mode)+"/"+note.name, func(b *testing.B) {
				out := result.New(New(defaults(mode)))
				defer out.Release()
				out.BeginTable(people)
				b.ReportAllocs()
				for b.Loop() {
					writePerson(out, note.text)
				}
			})
		}
	}
}

func TestRedactedRowAllocations(t *testing.T) {
	for _, note := range notes {
		out := result.New(New(defaults(config.PIIRedact)))
		out.BeginTable(people)
		if allocs := testing.AllocsPerRun(10_000, func() { writePerson(out, note.text) }); allocs > note.maxAllocs {
			t.Errorf("%s: a row takes %v allocations, want at most %v", note.name, allocs, note.maxAllocs)
		}
		out.Release()
	}
}

func BenchmarkNew(b *testing.B) {
	rules := defaults(config.PIIRedact)
	b.ReportAllocs()
	for b.Loop() {
		New(rules)
	}
}
