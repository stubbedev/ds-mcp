//go:build !race

package mongo

import (
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	benchDocuments       = 1000
	maxAllocsPerDocument = 26
)

func uniformDocuments(tb testing.TB) []bson.Raw {
	tb.Helper()
	raw, err := bson.Marshal(bson.D{
		{Key: "_id", Value: bson.ObjectID{1, 2, 3}},
		{Key: "name", Value: "a short text"},
		{Key: "price", Value: 1.5},
		{Key: "stock", Value: int64(42)},
		{Key: "size", Value: bson.D{{Key: "w", Value: int32(3)}, {Key: "h", Value: int32(4)}}},
	})
	if err != nil {
		tb.Fatal(err)
	}
	return slices.Repeat([]bson.Raw{raw}, benchDocuments)
}

func writeDocuments(tb testing.TB, raws []bson.Raw) {
	tb.Helper()
	out := result.New(nil)
	defer out.Release()
	if err := reading(benchDocuments, raws).write(tb.Context(), out); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkDocuments(b *testing.B) {
	raws := uniformDocuments(b)
	b.ReportAllocs()
	for b.Loop() {
		writeDocuments(b, raws)
	}
}

func TestDocumentAllocations(t *testing.T) {
	raws := uniformDocuments(t)
	perDocument := testing.AllocsPerRun(20, func() { writeDocuments(t, raws) }) / benchDocuments
	if perDocument > maxAllocsPerDocument {
		t.Errorf("a document takes %v allocations, want at most %d", perDocument, maxAllocsPerDocument)
	}
}
