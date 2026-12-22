package resident

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		rollup string
		want   Memory
		fails  bool
	}{
		"complete": {
			rollup: "00400000-7ffd [rollup]\nRss:   18432 kB\nPss:  9000 kB\nAnonymous:    3072 kB\nLazyFree: 0 kB\n",
			want:   Memory{Total: 18432, Anonymous: 3072},
		},
		"without the anonymous size": {rollup: "Rss: 18432 kB\n", fails: true},
		"not a number":               {rollup: "Rss: many kB\nAnonymous: 1 kB\n", fails: true},
		"empty":                      {fails: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parse(strings.NewReader(tt.rollup))
			if (err != nil) != tt.fails || got != tt.want {
				t.Errorf("parse = %+v, %v, want %+v, failure %t", got, err, tt.want, tt.fails)
			}
		})
	}
}

func TestFileBacked(t *testing.T) {
	t.Parallel()
	if got := (Memory{Total: 18432, Anonymous: 3072}).FileBacked().String(); got != "15.0 MiB" {
		t.Errorf("FileBacked = %s, want 15.0 MiB", got)
	}
}
