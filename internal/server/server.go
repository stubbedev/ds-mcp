// Package server exposes the configured sources as MCP tools and resources.
package server

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/result"
)

const instructions = "DataStore MCP exposes named database sources across SQL, document and " +
	"key-value engines through one tool set. Call list_sources first, then " +
	"schema to introspect, and query/execute to read/write. The query payload " +
	"is engine-native: a SQL string, a MongoDB command document, or a Redis " +
	"command array. Values too large for one result are truncated in place " +
	"with a read_more marker; call the read_more tool with the arguments " +
	"embedded in that marker to page through the rest."

const (
	maxMessageBytes = 16 << 20
	quietPeriod     = time.Second

	okay = "ok"
)

type Server struct {
	resolver       *registry.Resolver
	implementation *mcp.Implementation
	log            *slog.Logger
	freeMemory     *time.Timer
}

func New(resolver *registry.Resolver, version string, log *slog.Logger) *Server {
	return &Server{
		resolver:       resolver,
		implementation: &mcp.Implementation{Name: config.AppName, Version: version},
		log:            log,
		freeMemory:     stoppedTimer(debug.FreeOSMemory),
	}
}

// client is everything the server remembers about one session.
type client struct {
	resolver *registry.Resolver
	results  *result.Store
	roots    rootsSource
	workdirs []string
	// freeMemory returns the heap that the last calls grew once no more follow.
	freeMemory *time.Timer
}

func (s *Server) newSession(workdirs []string, middleware ...mcp.Middleware) *mcp.Server {
	roots := &sessionRoots{log: s.log}
	return s.serve(&client{
		resolver:   s.resolver,
		results:    result.NewStore(),
		roots:      roots,
		workdirs:   workdirs,
		freeMemory: s.freeMemory,
	}, roots.invalidate, middleware...)
}

// newStateless serves requests that share no session, so all of them share one
// result store and only its random ids keep the results of clients apart.
func (s *Server) newStateless(middleware ...mcp.Middleware) *mcp.Server {
	return s.serve(&client{
		resolver:   s.resolver,
		results:    result.NewStore(),
		roots:      noRoots{},
		freeMemory: s.freeMemory,
	}, func() {}, middleware...)
}

func (s *Server) serve(c *client, rootsChanged func(), middleware ...mcp.Middleware) *mcp.Server {
	server := mcp.NewServer(s.implementation, &mcp.ServerOptions{
		Instructions: instructions,
		Logger:       s.sdkLogger(),
		Capabilities: &mcp.ServerCapabilities{
			Tools:     &mcp.ToolCapabilities{},
			Resources: &mcp.ResourceCapabilities{},
		},
		RootsListChangedHandler: func(context.Context, *mcp.RootsListChangedRequest) { rootsChanged() }, //nolint:staticcheck // older clients still offer roots
	})
	for _, t := range tools {
		server.AddTool(t.definition, t.handler(c))
	}
	server.AddReceivingMiddleware(append(middleware, recoverPanics(s.log), c.serveResources, refuseUnoffered)...)
	return server
}

func (s *Server) sdkLogger() *slog.Logger { return slog.New(problemsOnly{s.log.Handler()}) }

// problemsOnly drops the lifecycle records the SDK logs for every request.
type problemsOnly struct{ slog.Handler }

func (h problemsOnly) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.Handler.Enabled(ctx, level)
}

func (h problemsOnly) WithAttrs(attrs []slog.Attr) slog.Handler {
	return problemsOnly{h.Handler.WithAttrs(attrs)}
}

func (h problemsOnly) WithGroup(name string) slog.Handler {
	return problemsOnly{h.Handler.WithGroup(name)}
}

func stoppedTimer(fire func()) *time.Timer {
	timer := time.AfterFunc(quietPeriod, fire)
	timer.Stop()
	return timer
}
