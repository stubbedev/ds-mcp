package result

import (
	"encoding/json/jsontext"
	"testing"
)

func writeRow(e *Encoder) {
	e.BeginRow()
	e.Int(42)
	e.String("a short text")
	e.Float(1.5)
	e.Bool(true)
	e.Null()
	e.Bytes([]byte("bytes"))
	e.EndRow()
}

var benchColumns = []string{"id", "name", "price", "ok", "gone", "raw"}

func BenchmarkRow(b *testing.B) {
	for name, r := range map[string]Redactor{"plain": nil, "keyed": masking("secret")} {
		b.Run(name, func(b *testing.B) {
			e := New(r)
			defer e.Release()
			e.BeginTable(benchColumns)
			b.ReportAllocs()
			for b.Loop() {
				writeRow(e)
			}
		})
	}
}

func BenchmarkJSONRow(b *testing.B) {
	doc := jsontext.Value(`{"_id":"abc","n":[1,2.5],"user":{"name":"x","age":3}}`)
	for name, r := range map[string]Redactor{"plain": nil, "keyed": masking("secret")} {
		b.Run(name, func(b *testing.B) {
			e := New(r)
			defer e.Release()
			e.BeginArray()
			b.ReportAllocs()
			b.SetBytes(int64(len(doc)))
			for b.Loop() {
				if err := e.JSON(doc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestScalarRowsDoNotAllocate(t *testing.T) {
	e := New(nil)
	defer e.Release()
	e.BeginTable(benchColumns)
	if perRow := testing.AllocsPerRun(10_000, func() { writeRow(e) }); perRow != 0 {
		t.Errorf("a row takes %v allocations", perRow)
	}
}
