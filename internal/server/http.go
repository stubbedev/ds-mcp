package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/logattr"
)

const (
	healthPath = "/healthz"

	headerSessionID       = "Mcp-Session-Id"
	headerProtocolVersion = "Mcp-Protocol-Version"
	headerMethod          = "Mcp-Method"

	// sessionlessProtocol is the first MCP version without sessions.
	sessionlessProtocol = "2026-07-28"

	readHeaderTimeout = 10 * time.Second
	keepAliveTimeout  = 2 * time.Minute

	maxHTTPSessions    = 256
	sessionIdleTimeout = 30 * time.Minute
	shutdownTimeout    = 30 * time.Second
)

type httpLimits struct {
	sessions    int
	sessionIdle time.Duration
	shutdown    time.Duration
}

var defaultHTTPLimits = httpLimits{
	sessions:    maxHTTPSessions,
	sessionIdle: sessionIdleTimeout,
	shutdown:    shutdownTimeout,
}

// ServeHTTP serves until ctx is done and then lets the running calls finish.
func (s *Server) ServeHTTP(ctx context.Context, cfg config.HTTP) error {
	service, err := s.newHTTPService(cfg, defaultHTTPLimits)
	if err != nil {
		return err
	}
	listener, err := new(net.ListenConfig).Listen(ctx, dial.NetworkTCP, cfg.Addr)
	if err != nil {
		return fmt.Errorf("open the http address %q: %w", cfg.Addr, err)
	}
	s.log.Info("serving over http", "listener", listener.Addr().String(), "endpoint", cfg.Path)
	if err := service.serve(ctx, listener); err != nil {
		return fmt.Errorf("serve over http: %w", err)
	}
	return nil
}

type httpService struct {
	server    *Server
	path      string
	admission admission
	limits    httpLimits

	sessions    *httpSessions
	requests    *liveRequests
	streams     *eventStreams
	sessionless http.Handler
	sessionful  http.Handler
	// handshaken serves protocols before sessionlessProtocol.
	handshaken http.Handler
}

type sessionServerKey struct{}

func (s *Server) newHTTPService(cfg config.HTTP, limits httpLimits) (*httpService, error) {
	if !strings.HasPrefix(cfg.Path, "/") {
		return nil, fmt.Errorf("http.path %q does not start with a slash", cfg.Path)
	}
	admission, err := newAdmission(cfg.AllowedOrigins)
	if err != nil {
		return nil, err
	}
	h := &httpService{
		server:    s,
		path:      cfg.Path,
		admission: admission,
		limits:    limits,
		sessions:  newHTTPSessions(limits.sessions),
		requests:  new(liveRequests),
		streams:   newEventStreams(),
	}
	options := mcp.StreamableHTTPOptions{
		Logger:                       s.sdkLogger(),
		SessionTimeout:               limits.sessionIdle,
		MaxRequestBodyBytes:          maxMessageBytes,
		PropagateRequestCancellation: true,
		// h.admission makes this decision, also for hosts the config allows.
		DisableLocalhostProtection: true,
	}
	h.sessionful = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		own, _ := r.Context().Value(sessionServerKey{}).(*mcp.Server)
		return own
	}, &options)
	options.Stateless, options.JSONResponse = true, cfg.JSONResponse
	shared := s.newStateless(h.requests.cancelWithRequest)
	h.sessionless = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return shared }, &options)
	h.handshaken = h.sessionless
	if !cfg.Stateless {
		h.handshaken = http.HandlerFunc(h.serveSession)
	}
	return h, nil
}

func (h *httpService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case h.path, h.path + "/":
		h.serveMCP(w, r)
	case healthPath:
		serveHealth(w, r)
	default:
		http.NotFound(w, r)
	}
}

func serveHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.WriteString(w, okay)
}

func (h *httpService) serveMCP(w http.ResponseWriter, r *http.Request) {
	if err := h.admission.refuse(r); err != nil {
		http.Error(w, "Forbidden: "+err.Error(), http.StatusForbidden)
		return
	}
	r, done := h.streams.admit(r)
	defer done()
	defer h.requests.track(r)()
	if r.Header.Get(headerProtocolVersion) >= sessionlessProtocol {
		h.sessionless.ServeHTTP(w, r)
		return
	}
	h.handshaken.ServeHTTP(w, r)
}

func (h *httpService) serveSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get(headerSessionID) != "" {
		h.sessionful.ServeHTTP(w, r)
		return
	}
	if !h.sessions.reserve() {
		h.server.log.Warn("refused a session: too many are open", "maximum", h.limits.sessions)
		http.Error(w, "too many open sessions", http.StatusServiceUnavailable)
		return
	}
	own := h.server.newSession(nil, h.requests.cancelWithRequest)
	defer h.sessions.settle(own)
	h.sessionful.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionServerKey{}, own)))
}

// serve sets no write timeout: it would cut long queries and event streams.
func (h *httpService) serve(ctx context.Context, listener net.Listener) error {
	server := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       keepAliveTimeout,
		ErrorLog:          slog.NewLogLogger(h.server.log.Handler(), slog.LevelWarn),
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	defer h.sessions.close()
	defer h.streams.end()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	h.server.log.Info("shutting down once the running calls end", "within", h.limits.shutdown)
	h.streams.endAfterCalls()
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.limits.shutdown)
	defer cancel()
	err := server.Shutdown(limited)
	if errors.Is(err, context.DeadlineExceeded) {
		h.server.log.Warn("cancelling the calls that are still running", logattr.Error(err))
		err = server.Close()
	}
	return err
}
