package server

import "testing"

func BenchmarkCall(b *testing.B) {
	f := newFixture(b, oneSource())
	client := f.connect(b, newClient())
	for _, query := range []string{"limit", "table"} {
		b.Run(query, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if text, answer := call(b, client, toolQuery, queryOf(query)); answer.IsError {
					b.Fatal(text)
				}
			}
		})
	}
}
