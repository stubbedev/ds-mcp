package sqlguard

import (
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestRunnable(t *testing.T) {
	t.Parallel()
	for sql, runs := range map[string]bool{
		"COPY t FROM STDIN":                            false,
		"copy s.t (a, b) from stdin with (format csv)": false,
		"/* load */ COPY BINARY t FROM STDIN;":         false,
		"COPY t TO STDOUT":                             false,
		"COPY (SELECT * FROM stdin) TO STDOUT":         false,
		"COPY (SELECT * FROM stdin) TO '/tmp/x'":       true,
		`COPY "stdin" FROM '/tmp/x'`:                   true,
		"COPY t FROM PROGRAM 'cat'":                    true,
		"INSERT INTO t SELECT * FROM stdin":            true,
		"INSERT INTO t VALUES ('COPY t FROM STDIN')":   true,
		"": true,
	} {
		if err := Inspect(config.Postgres, sql).Runnable(); (err == nil) != runs {
			t.Errorf("%s: %v", sql, err)
		}
	}
	if err := Inspect(config.MySQL, "COPY t FROM STDIN").Runnable(); err != nil {
		t.Errorf("mysql leaves its syntax to the server: %v", err)
	}
}
