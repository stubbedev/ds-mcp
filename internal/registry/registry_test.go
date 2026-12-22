package registry

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source"
)

type fakeSource struct {
	source.Source
	password string
	closes   atomic.Int32
	closeErr error
}

func (f *fakeSource) Close() error {
	f.closes.Add(1)
	return f.closeErr
}

func fakeFactory(_ string, cfg config.Source) (source.Source, error) {
	return &fakeSource{password: cfg.Password}, nil
}

func open(t *testing.T, r *Registry, name string) *fakeSource {
	t.Helper()
	entry, err := r.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	src, err := entry.Source()
	if err != nil {
		t.Fatal(err)
	}
	return src.(*fakeSource)
}

func TestRegistryDescribesItsSources(t *testing.T) {
	t.Parallel()
	timeout := uint32(3)
	rules := &config.PIIRules{Mode: config.PIIHash}
	r := New(&config.Config{QueryTimeoutSeconds: &timeout, Sources: map[string]config.Source{
		"b": {Engine: config.Redis, ReadOnly: true, SSH: &config.SSH{}},
		"a": {Engine: config.MySQL, Description: "first", PII: rules},
	}}, fakeFactory)
	want := []Info{
		{Name: "a", Engine: config.MySQL, Description: "first", PII: rules},
		{Name: "b", Engine: config.Redis, ReadOnly: true, Remote: true},
	}
	if got := r.List(); !slices.Equal(got, want) {
		t.Errorf("List() = %+v", got)
	}
	if r.QueryTimeout() != 3*time.Second {
		t.Errorf("QueryTimeout() = %s", r.QueryTimeout())
	}
	if _, err := r.Get("x"); err == nil || !strings.Contains(err.Error(), `unknown source "x" (known: a, b)`) {
		t.Errorf("Get(x): %v", err)
	}
}

func TestSourcesOpenOnceOnFirstUse(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	var calls int
	src := &fakeSource{closeErr: errors.New("stuck")}
	r := New(&config.Config{Sources: map[string]config.Source{"a": {}, "unused": {}}},
		func(string, config.Source) (source.Source, error) {
			calls++
			if calls == 1 {
				return nil, refused
			}
			return src, nil
		})
	entry, err := r.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("connected before first use")
	}
	if _, err := entry.Source(); !errors.Is(err, refused) || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("first use: %v", err)
	}
	for range 2 {
		if got, err := entry.Source(); err != nil || got != source.Source(src) {
			t.Errorf("Source() = %v, %v", got, err)
		}
	}
	if calls != 2 {
		t.Errorf("factory called %d times, want a retry and then reuse", calls)
	}
	if err := r.Close(); !errors.Is(err, src.closeErr) || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("Close() = %v", err)
	}
	if err := r.Close(); err != nil || src.closes.Load() != 1 {
		t.Errorf("second Close() = %v after %d closes", err, src.closes.Load())
	}
	if _, err := entry.Source(); err == nil {
		t.Error("a closed registry opened a source")
	}
}

func write(t *testing.T, path, content string, modified time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

const secretConfig = `{"sources":{"a":{"engine":"mysql","password":"${PW}"}}}`

func newLoader(t *testing.T, vars map[string]string) *config.Loader {
	t.Helper()
	loader, err := config.NewLoader(config.Environment{
		Lookup: func(name string) (string, bool) { v, ok := vars[name]; return v, ok },
	}, slog.New(slog.DiscardHandler), false)
	if err != nil {
		t.Fatal(err)
	}
	return loader
}

func newResolver(t *testing.T, global *config.Config, loader ConfigLoader) *Resolver {
	t.Helper()
	r := NewResolver(global, loader, fakeFactory, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func lease(t *testing.T, r *Resolver, roots ...string) *Lease {
	t.Helper()
	l, err := r.ForRoots(t.Context(), roots)
	if err != nil {
		t.Fatal(err)
	}
	if l == nil {
		t.Fatal("no workspace config found")
	}
	return l
}

func TestWorkspaceRegistryFollowsItsFiles(t *testing.T) {
	t.Parallel()
	start := time.Now().Truncate(time.Second)
	later := start.Add(10 * time.Second)
	cfgFile, dotenv := config.WorkspaceFileName, config.DotenvFileName
	for name, tc := range map[string]struct {
		change func(t *testing.T, dir string)
		want   string
		same   bool
	}{
		"nothing changed": {
			change: func(*testing.T, string) {},
			want:   "one", same: true,
		},
		"config touched": {
			change: func(t *testing.T, dir string) { write(t, filepath.Join(dir, cfgFile), secretConfig, later) },
			want:   "one",
		},
		"config resized within a second": {
			change: func(t *testing.T, dir string) { write(t, filepath.Join(dir, cfgFile), secretConfig+"\n", start) },
			want:   "one",
		},
		".env changed": {
			change: func(t *testing.T, dir string) { write(t, filepath.Join(dir, dotenv), "PW=two", later) },
			want:   "two",
		},
		".env resized within a second": {
			change: func(t *testing.T, dir string) { write(t, filepath.Join(dir, dotenv), "PW=three", start) },
			want:   "three",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write(t, filepath.Join(dir, cfgFile), secretConfig, start)
			write(t, filepath.Join(dir, dotenv), "PW=one", start)
			r := newResolver(t, nil, newLoader(t, nil))
			first := lease(t, r, t.TempDir(), dir)
			defer first.Release()
			if got := open(t, first.Registry, "a").password; got != "one" {
				t.Fatalf("password = %q", got)
			}
			tc.change(t, dir)
			second := lease(t, r, dir)
			defer second.Release()
			if (first.Registry == second.Registry) != tc.same {
				t.Errorf("same registry = %t, want %t", !tc.same, tc.same)
			}
			if got := open(t, second.Registry, "a").password; got != tc.want {
				t.Errorf("password = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAddedAndRemovedDotenvArePickedUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dotenv := filepath.Join(dir, config.DotenvFileName)
	write(t, filepath.Join(dir, config.WorkspaceFileName), secretConfig, time.Now())
	r := newResolver(t, nil, newLoader(t, nil))

	if _, err := r.ForRoots(t.Context(), []string{dir}); err == nil || !strings.Contains(err.Error(), "PW not set") {
		t.Fatalf("without .env: %v", err)
	}
	write(t, dotenv, "PW=added", time.Now())
	l := lease(t, r, dir)
	if got := open(t, l.Registry, "a").password; got != "added" {
		t.Errorf("password = %q", got)
	}
	l.Release()
	if err := os.Remove(dotenv); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ForRoots(t.Context(), []string{dir}); err == nil || !strings.Contains(err.Error(), "PW not set") {
		t.Errorf("after removing .env: %v", err)
	}
}

func TestRootsWithoutAConfig(t *testing.T) {
	t.Parallel()
	r := newResolver(t, nil, newLoader(t, nil))
	file := filepath.Join(t.TempDir(), "file")
	write(t, file, "", time.Now())
	l, err := r.ForRoots(t.Context(), []string{t.TempDir(), file, "/does/not/exist"})
	if l != nil || err != nil {
		t.Errorf("got %v, %v", l, err)
	}
	if l, err := r.Global(); l != nil || err != nil {
		t.Errorf("Global() = %v, %v", l, err)
	}
}

func TestRemovedConfigClosesItsRegistry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, config.WorkspaceFileName)
	write(t, path, secretConfig, time.Now())
	r := newResolver(t, nil, newLoader(t, map[string]string{"PW": "x"}))
	l := lease(t, r, dir)
	src := open(t, l.Registry, "a")
	l.Release()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if l, err := r.ForRoots(t.Context(), []string{dir}); l != nil || err != nil {
		t.Fatalf("got %v, %v", l, err)
	}
	r.retired.Wait()
	if src.closes.Load() != 1 {
		t.Errorf("closed %d times", src.closes.Load())
	}
}

func TestReplacedRegistryClosesWithItsLastUser(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, config.WorkspaceFileName)
	write(t, path, secretConfig, time.Now())
	r := newResolver(t, nil, newLoader(t, map[string]string{"PW": "x"}))
	first, second := lease(t, r, dir), lease(t, r, dir)
	src := open(t, first.Registry, "a")

	write(t, path, secretConfig, time.Now().Add(time.Minute))
	lease(t, r, dir).Release()
	r.retired.Wait()
	if src.closes.Load() != 0 {
		t.Fatal("closed under two running calls")
	}
	first.Release()
	first.Release()
	if src.closes.Load() != 0 {
		t.Fatal("closed under a running call")
	}
	second.Release()
	if src.closes.Load() != 1 {
		t.Errorf("closed %d times", src.closes.Load())
	}
}

func TestResolverClose(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, config.WorkspaceFileName), secretConfig, time.Now())
	r := newResolver(t, &config.Config{Sources: map[string]config.Source{"g": {}}}, newLoader(t, map[string]string{"PW": "x"}))
	global, err := r.Global()
	if err != nil {
		t.Fatal(err)
	}
	busy, idle := open(t, global.Registry, "g"), lease(t, r, dir)
	idleSource := open(t, idle.Registry, "a")
	idle.Release()

	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if busy.closes.Load() != 0 || idleSource.closes.Load() != 1 {
		t.Errorf("busy closed %d times, idle %d times", busy.closes.Load(), idleSource.closes.Load())
	}
	global.Release()
	if busy.closes.Load() != 1 {
		t.Errorf("busy closed %d times after its release", busy.closes.Load())
	}
	if _, err := r.ForRoots(t.Context(), []string{dir}); !errors.Is(err, errClosed) {
		t.Errorf("ForRoots after Close: %v", err)
	}
	if _, err := r.Global(); !errors.Is(err, errClosed) {
		t.Errorf("Global after Close: %v", err)
	}
}

type loaderFunc func(path string) (*config.Config, error)

func (f loaderFunc) Load(path string) (*config.Config, error) { return f(path) }

func TestLoadingOneRootDoesNotBlockAnother(t *testing.T) {
	t.Parallel()
	slow, fast := t.TempDir(), t.TempDir()
	for _, dir := range []string{slow, fast} {
		write(t, filepath.Join(dir, config.WorkspaceFileName), "", time.Now())
	}
	synctest.Test(t, func(t *testing.T) {
		unblock := make(chan struct{})
		var slowLoads atomic.Int32
		r := NewResolver(nil, loaderFunc(func(path string) (*config.Config, error) {
			if filepath.Dir(path) == slow {
				slowLoads.Add(1)
				<-unblock
			}
			return &config.Config{}, nil
		}), fakeFactory, slog.New(slog.DiscardHandler))

		var callers sync.WaitGroup
		for range 3 {
			callers.Go(func() {
				l, err := r.ForRoots(context.Background(), []string{slow})
				if err != nil {
					t.Error(err)
					return
				}
				l.Release()
			})
		}
		synctest.Wait()
		lease(t, r, fast).Release()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := r.ForRoots(ctx, []string{slow}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("waiting past the deadline: %v", err)
		}
		close(unblock)
		callers.Wait()
		if slowLoads.Load() != 1 {
			t.Errorf("loaded %d times for concurrent callers", slowLoads.Load())
		}
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
}

func TestParseRoots(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		values []string
		want   []string
	}{
		"uris and paths":     {[]string{"file:///work/a,file:///work/b", "/plain/c"}, []string{"/work/a", "/work/b", "/plain/c"}},
		"relative and empty": {[]string{"relative/x, ,file://nothost", "file:", "https://h/x"}, nil},
		"percent-encoded":    {[]string{"file:///my%20work/%C3%A6/a%2Cb"}, []string{"/my work/æ/a,b"}},
		"localhost":          {[]string{"file://localhost/a", "file://elsewhere/b"}, []string{"/a"}},
		"plain percent sign": {[]string{"/100%25/x"}, []string{"/100%25/x"}},
		"malformed escape":   {[]string{"file:///a%zz"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := ParseRootHeader(tc.values); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	if got := ParseRoots([]string{"file:///a,b"}); !slices.Equal(got, []string{"/a,b"}) {
		t.Errorf("a single root was split: %q", got)
	}
}
