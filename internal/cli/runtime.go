package cli

import (
	"os"
	"runtime"
	"runtime/debug"
	"sync"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	envGCPercent = "GOGC"
	envMaxProcs  = "GOMAXPROCS"

	gcPercentInUse  = 50
	stdioProcessors = 2
)

// collectSooner lowers the GC target when the first source opens. Doing it at
// the start would add a collection, and its memory, to a server that only idles.
func collectSooner(open registry.Factory) registry.Factory {
	if _, chosen := os.LookupEnv(envGCPercent); chosen {
		return open
	}
	lower := sync.OnceFunc(func() { debug.SetGCPercent(gcPercentInUse) })
	return func(name string, cfg config.Source) (source.Source, error) {
		lower()
		return open(name, cfg)
	}
}

// limitProcessors fits the one client of a stdio server; each processor keeps its own memory caches.
func limitProcessors() {
	if _, chosen := os.LookupEnv(envMaxProcs); !chosen {
		runtime.GOMAXPROCS(min(stdioProcessors, runtime.GOMAXPROCS(0)))
	}
}
