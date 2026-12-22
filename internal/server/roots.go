package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/logattr"
	"github.com/stubbedev/ds-mcp/internal/registry"
)

const (
	rootsTimeout    = 5 * time.Second
	rootsRetryDelay = time.Minute
)

// rootHeaders let a client or a trusted proxy name the workspace of an HTTP request.
var rootHeaders = []string{"X-Repo-Root", "X-Mcp-Roots", "X-Mcp-Root", "Mcp-Roots", "Mcp-Root"}

var errNoSources = errors.New("no sources configured; add a " + config.WorkspaceFileName +
	" to your workspace root, start the server with --config, or (over HTTP) send the workspace path in an " +
	rootHeaders[0] + " header")

type askRoots func(ctx context.Context) ([]string, error)

// caller is what a request reveals about the workspace it comes from.
type caller struct {
	header http.Header
	ask    askRoots
}

func callerOf[P mcp.Params](req *mcp.ServerRequest[P]) caller {
	var from caller
	if req.Extra != nil {
		from.header = req.Extra.Header
	}
	if mayAskRoots(req) {
		from.ask = func(ctx context.Context) ([]string, error) { return listRoots(ctx, req.Session) }
	}
	return from
}

// mayAskRoots excludes requests that carry their own protocol version: from
// 2026-07-28 on, which introduced that, a server may not send requests.
func mayAskRoots[P mcp.Params](req *mcp.ServerRequest[P]) bool {
	if mcp.HasParams(req) {
		if _, sessionless := req.Params.GetMeta()[mcp.MetaKeyProtocolVersion]; sessionless {
			return false
		}
	}
	capabilities := req.ClientCapabilities()
	return capabilities != nil && capabilities.RootsV2 != nil //nolint:staticcheck // older clients still offer roots
}

func listRoots(ctx context.Context, session *mcp.ServerSession) ([]string, error) {
	answer, err := session.ListRoots(ctx, nil) //nolint:staticcheck // older clients still offer roots
	if err != nil {
		return nil, fmt.Errorf("ask the client for its roots: %w", err)
	}
	uris := make([]string, len(answer.Roots))
	for i, root := range answer.Roots {
		uris[i] = root.URI
	}
	return registry.ParseRoots(uris), nil
}

func withParents(dir string) []string {
	dirs := []string{dir}
	for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(dir) {
		dirs = append(dirs, parent)
		dir = parent
	}
	return dirs
}

func (c *client) lease(ctx context.Context, from caller) (*registry.Lease, error) {
	var named []string
	for _, name := range rootHeaders {
		named = append(named, registry.ParseRootHeader(from.header.Values(name))...)
	}
	if len(named) > 0 {
		lease, err := c.resolver.ForRoots(ctx, named)
		if lease == nil && err == nil {
			err = errors.New("no " + config.WorkspaceFileName + " found in the roots supplied via headers")
		}
		return lease, err
	}
	if from.ask != nil {
		if lease, err := c.resolver.ForRoots(ctx, c.roots.list(ctx, from.ask)); lease != nil || err != nil {
			return lease, err
		}
	}
	if lease, err := c.resolver.ForRoots(ctx, c.workdirs); lease != nil || err != nil {
		return lease, err
	}
	lease, err := c.resolver.Global()
	if lease == nil && err == nil {
		err = errNoSources
	}
	return lease, err
}

type rootsSource interface {
	list(ctx context.Context, ask askRoots) []string
}

type noRoots struct{}

func (noRoots) list(context.Context, askRoots) []string { return nil }

// sessionRoots asks one client for its roots once, until that client reports a change.
type sessionRoots struct {
	log *slog.Logger

	mu     sync.Mutex
	latest *rootsAnswer
}

type rootsAnswer struct {
	arrived chan struct{}
	roots   []string
	err     error
	retryAt time.Time
}

func (s *sessionRoots) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = nil
}

func (s *sessionRoots) list(ctx context.Context, ask askRoots) []string {
	answer := s.answer(ctx, ask)
	select {
	case <-answer.arrived:
		return answer.roots
	case <-ctx.Done():
		return nil
	}
}

func (s *sessionRoots) answer(ctx context.Context, ask askRoots) *rootsAnswer {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest == nil || s.latest.expired() {
		s.latest = &rootsAnswer{arrived: make(chan struct{})}
		go s.latest.fetch(context.WithoutCancel(ctx), ask, s.log)
	}
	return s.latest
}

func (a *rootsAnswer) fetch(ctx context.Context, ask askRoots, log *slog.Logger) {
	defer close(a.arrived)
	ctx, cancel := context.WithTimeout(ctx, rootsTimeout)
	defer cancel()
	a.roots, a.err = ask(ctx)
	if a.err == nil {
		return
	}
	if ctx.Err() != nil {
		a.retryAt = time.Now().Add(rootsRetryDelay)
	}
	log.Warn("the client's workspace is unknown", logattr.Error(a.err))
}

func (a *rootsAnswer) expired() bool {
	select {
	case <-a.arrived:
		return a.err != nil && !time.Now().Before(a.retryAt)
	default:
		return false
	}
}
