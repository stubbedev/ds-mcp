package server

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestWorkspaceOrder(t *testing.T) {
	t.Parallel()
	rooted, working := workspaceWith(t, "rooted"), workspaceWith(t, "working")
	nested := withParents(filepath.Join(working, "src", "deep"))
	for name, tc := range map[string]struct {
		roots    []string
		workdirs []string
		want     string
	}{
		"roots beat the working directory":       {[]string{t.TempDir(), rooted}, nested, "rooted"},
		"roots without a config are passed over": {[]string{t.TempDir()}, nested, "working"},
		"a parent of the working directory":      {nil, nested, "working"},
		"the global config comes last":           {[]string{t.TempDir()}, []string{t.TempDir()}, "db"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := sourceNames(t, newFixture(t, oneSource()).connect(t, newClient(tc.roots...), tc.workdirs...)); got != tc.want {
				t.Errorf("sources are %q, want %q", got, tc.want)
			}
		})
	}
	if got := sourceNames(t, newFixture(t, nil).connect(t, newClient())); got != errNoSources.Error() {
		t.Errorf("without any config: %q", got)
	}
}

func countRootRequests(client *mcp.Client) *atomic.Int64 {
	asked := new(atomic.Int64)
	client.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "roots/list" {
				asked.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	return asked
}

func TestRootsAreAskedOncePerChange(t *testing.T) {
	t.Parallel()
	first, second := workspaceWith(t, "first"), workspaceWith(t, "second")
	client := newClient(first)
	asked := countRootRequests(client)
	session := newFixture(t, nil).connect(t, client)
	for range 3 {
		if got := sourceNames(t, session); got != "first" {
			t.Fatalf("sources are %q", got)
		}
	}
	if asked.Load() != 1 {
		t.Errorf("the client was asked %d times", asked.Load())
	}
	client.RemoveRoots("file://" + first)               //nolint:staticcheck // older clients still offer roots
	client.AddRoots(&mcp.Root{URI: "file://" + second}) //nolint:staticcheck // older clients still offer roots
	eventually(t, "following the change", func() bool { return sourceNames(t, session) == "second" })
}

func TestAClientThatNeverAnswersRootsDoesNotHangCalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSource())
	synctest.Test(t, func(t *testing.T) {
		client := newClient(t.TempDir())
		var asked atomic.Int64
		client.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if method == "roots/list" {
					asked.Add(1)
					<-ctx.Done()
				}
				return next(ctx, method, req)
			}
		})
		session := f.connect(t, client)
		took := func() time.Duration {
			start := time.Now()
			if got := sourceNames(t, session); got != "db" {
				t.Errorf("sources are %q", got)
			}
			return time.Since(start)
		}
		if waited := took(); waited != rootsTimeout {
			t.Errorf("the first call took %s, want %s", waited, rootsTimeout)
		}
		if waited := took(); waited != 0 || asked.Load() != 1 {
			t.Errorf("the second call took %s and the client was asked %d times", waited, asked.Load())
		}
		time.Sleep(rootsRetryDelay)
		if waited := took(); waited != rootsTimeout || asked.Load() != 2 {
			t.Errorf("after %s a call took %s and the client was asked %d times", rootsRetryDelay, waited, asked.Load())
		}
		if !strings.Contains(f.logged.String(), "workspace is unknown") {
			t.Error("the failure was not logged")
		}
		session.Close()
	})
}
