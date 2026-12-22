//go:build perf && linux && amd64

// Package perf holds a ds-mcp binary to its budget of memory, start time and system calls.
package perf

import (
	"cmp"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/test/perf/resident"
)

const (
	mebibyte    resident.KiB = 1 << 10
	maxIdle                  = 6 * mebibyte
	maxLoaded                = 9 * mebibyte
	maxStart                 = 10 * time.Millisecond
	maxSyscalls syscalls     = 500
)

const (
	idleRuns        = 11
	loadRuns        = 3
	startRuns       = 51
	syscallRuns     = 11
	callsUnderLoad  = 2000
	unmeasuredStart = 3
)

func TestIdleMemory(t *testing.T) {
	runs := repeat(idleRuns, func() resident.Memory {
		s := start(t, launch{binary: subject})
		defer s.stop(t)
		s.listTools(t)
		return s.memory(t)
	})
	withinMemory(t, runs, maxIdle)
}

func TestMemoryUnderLoad(t *testing.T) {
	for _, w := range workloads {
		t.Run(w.engine, func(t *testing.T) {
			runs := repeat(loadRuns, func() resident.Memory {
				s := start(t, launch{binary: subject, config: w.prepare(t)})
				defer s.stop(t)
				s.listTools(t)
				for _, setup := range w.setup {
					s.call(t, setup)
				}
				for i := range callsUnderLoad {
					s.call(t, w.calls[i%len(w.calls)])
				}
				return s.memory(t)
			})
			withinMemory(t, runs, maxLoaded)
		})
	}
}

func TestStartTime(t *testing.T) {
	measure := func() time.Duration {
		begin := time.Now()
		s := start(t, launch{binary: subject})
		elapsed := time.Since(begin)
		s.stop(t)
		return elapsed
	}
	repeat(unmeasuredStart, measure)
	within(t, repeat(startRuns, measure), maxStart)
}

func TestSyscalls(t *testing.T) {
	within(t, repeat(syscallRuns, func() syscalls { return countSyscalls(t) }), maxSyscalls)
}

func repeat[V any](times int, measure func() V) []V {
	values := make([]V, times)
	for i := range values {
		values[i] = measure()
	}
	return values
}

// withinMemory limits private memory, the part that the system cannot reclaim.
func withinMemory(t *testing.T, runs []resident.Memory, limit resident.KiB) {
	t.Helper()
	slices.SortFunc(runs, func(a, b resident.Memory) int { return cmp.Compare(a.Anonymous, b.Anonymous) })
	middle := runs[len(runs)/2]
	t.Logf("the median run holds %s in all, of which %s is pages of the binary that the system can reclaim", middle.Total, middle.FileBacked())
	private := make([]resident.KiB, len(runs))
	for i, run := range runs {
		private[i] = run.Anonymous
	}
	within(t, private, limit)
}

type quantity interface {
	cmp.Ordered
	fmt.Stringer
}

func within[V quantity](t *testing.T, runs []V, limit V) {
	t.Helper()
	slices.Sort(runs)
	median := runs[len(runs)/2]
	t.Logf("median %s of %d runs from %s to %s, limit %s", median, len(runs), runs[0], runs[len(runs)-1], limit)
	if median > limit {
		t.Errorf("the median %s is over the limit of %s", median, limit)
	}
}
