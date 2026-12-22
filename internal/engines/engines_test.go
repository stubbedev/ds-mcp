package engines

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestFactoryOpensEveryEngineWithoutConnecting(t *testing.T) {
	t.Parallel()
	for _, engine := range slices.Sorted(maps.Keys(constructors)) {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			src, err := Factory(slog.New(slog.DiscardHandler))("db", config.Source{Engine: engine, Host: "127.0.0.1", Port: 1, Path: "x.db"})
			if err != nil {
				t.Fatal(err)
			}
			if err := src.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestFactoryRefusesAnEngineItDoesNotKnow(t *testing.T) {
	t.Parallel()
	src, err := Factory(slog.New(slog.DiscardHandler))("db", config.Source{Engine: "duckdb"})
	if src != nil || err == nil || !strings.Contains(err.Error(), "duckdb") {
		t.Errorf("got %v, %v", src, err)
	}
}
