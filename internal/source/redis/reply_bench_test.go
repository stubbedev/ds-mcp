//go:build !race

package redis

import (
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	benchElements       = 1000
	maxAllocsPerElement = 1.1
)

var benchReplies = []struct {
	name  string
	reply []byte
}{
	{"list", wire("*1000" + strings.Repeat("\r\n$12\r\na short text", benchElements))},
	{"map", wire("%1000" + strings.Repeat("\r\n$4\r\nname\r\n:42", benchElements))},
}

func writeReply(tb testing.TB, reply []byte, mode config.PIIMode) {
	tb.Helper()
	out := newEncoder(mode)
	defer out.Release()
	w := &writer{rest: reply, out: out, mode: mode}
	if err := w.value(); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkReply(b *testing.B) {
	for _, r := range benchReplies {
		for name, mode := range map[string]config.PIIMode{"plain": "", "redacted": config.PIIRedact} {
			b.Run(r.name+"/"+name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(r.reply)))
				for b.Loop() {
					writeReply(b, r.reply, mode)
				}
			})
		}
	}
}

func TestReplyAllocations(t *testing.T) {
	for _, r := range benchReplies {
		perElement := testing.AllocsPerRun(100, func() { writeReply(t, r.reply, "") }) / benchElements
		if perElement > maxAllocsPerElement {
			t.Errorf("%s: an element takes %v allocations, want at most %v", r.name, perElement, maxAllocsPerElement)
		}
	}
}
