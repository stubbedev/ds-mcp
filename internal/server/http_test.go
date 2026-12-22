package server

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

type httpFixture struct {
	fixture
	service *httpService
	base    string
	stop    context.CancelFunc
	stopped chan error
}

func serveHTTP(t testing.TB, f fixture, cfg config.HTTP, limits httpLimits) httpFixture {
	t.Helper()
	cfg.Path = "/mcp"
	service, err := f.newHTTPService(cfg, limits)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	served := httpFixture{fixture: f, service: service, base: "http://" + listener.Addr().String(), stop: stop, stopped: make(chan error, 1)}
	go func() {
		served.stopped <- service.serve(ctx, listener)
		close(served.stopped)
	}()
	t.Cleanup(func() {
		stop()
		for range served.stopped {
		}
	})
	return served
}

type withHeader struct {
	http.RoundTripper
	header http.Header
}

func (h withHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	maps.Copy(r.Header, h.header)
	return h.RoundTripper.RoundTrip(r)
}

func (h httpFixture) transport(t testing.TB, header http.Header) *mcp.StreamableClientTransport {
	pool := &http.Transport{}
	t.Cleanup(pool.CloseIdleConnections)
	return &mcp.StreamableClientTransport{Endpoint: h.base + "/mcp", HTTPClient: &http.Client{Transport: withHeader{pool, header}}}
}

func (h httpFixture) open(t testing.TB, client *mcp.Client) *mcp.ClientSession {
	t.Helper()
	return attach(t, client, h.transport(t, nil))
}

const queryMessage = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query","arguments":{"source":"db","query":%q}%s}}`

const sessionlessMeta = `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func (h httpFixture) post(t testing.TB, ctx context.Context, body string, header http.Header) (*http.Response, error) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	maps.Copy(request.Header, header)
	if host := header.Get("Host"); host != "" {
		request.Host = host
	}
	return http.DefaultClient.Do(request)
}

func sessionlessHeader(method, name string) http.Header {
	header := http.Header{}
	header.Set("Mcp-Protocol-Version", "2026-07-28")
	header.Set("Mcp-Method", method)
	if name != "" {
		header.Set("Mcp-Name", name)
	}
	return header
}

func TestConcurrentHTTPClientsKeepTheirOwnSources(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, nil), config.HTTP{}, defaultHTTPLimits)
	const clients = 8
	outcomes := make(chan string, clients)
	for i := range clients {
		own := fmt.Sprintf("source%d", i)
		session := h.open(t, newClient(workspaceWith(t, own)))
		go func() {
			for range 20 {
				if got := sourceNames(t, session); got != own {
					outcomes <- fmt.Sprintf("the client of %s sees %q", own, got)
					return
				}
			}
			outcomes <- ""
		}()
	}
	for range clients {
		if problem := receive(t, outcomes, "listing the sources"); problem != "" {
			t.Error(problem)
		}
	}
}

func TestStoredResultsBelongToOneSession(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, defaultHTTPLimits)
	owner, stranger := h.open(t, newClient()), h.open(t, newClient())
	args := arguments{"id": storedID(t, owner)}
	if text, answer := call(t, owner, result.ReadMoreTool, args); answer.IsError {
		t.Errorf("the owner cannot read its result: %s", text)
	}
	if text, answer := call(t, stranger, result.ReadMoreTool, args); !answer.IsError || !strings.Contains(text, "unknown or evicted") {
		t.Errorf("another session read the result: %.200s", text)
	}
}

func TestReadMoreFollowsAStatelessCall(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{Stateless: true, JSONResponse: true}, defaultHTTPLimits)
	id := storedID(t, h.open(t, newClient()))
	if text, answer := call(t, h.open(t, newClient()), result.ReadMoreTool, arguments{"id": id, "pointer": "/text"}); answer.IsError {
		t.Errorf("a later request cannot read the result: %s", text)
	}
}

func TestAnEndedSessionIsReleased(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		idle time.Duration
		end  func(*mcp.ClientSession)
	}{
		"by the client":   {defaultHTTPLimits.sessionIdle, func(s *mcp.ClientSession) { s.Close() }},
		"by being unused": {3 * time.Second, func(*mcp.ClientSession) {}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			limits := defaultHTTPLimits
			limits.sessionIdle = tc.idle
			h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, limits)
			var held []weak.Pointer[mcp.ServerSession]
			var clients []*mcp.ClientSession
			for range 10 {
				session := h.open(t, newClient(t.TempDir()))
				storedID(t, session)
				clients = append(clients, session)
			}
			h.service.sessions.mu.Lock()
			for session := range h.service.sessions.open {
				held = append(held, weak.Make(session))
			}
			h.service.sessions.mu.Unlock()
			if len(held) != len(clients) {
				t.Fatalf("%d sessions are open, want %d", len(held), len(clients))
			}
			for _, session := range clients {
				tc.end(session)
			}
			eventually(t, "releasing every session", func() bool {
				runtime.GC()
				for _, session := range held {
					if session.Value() != nil {
						return false
					}
				}
				return len(h.service.sessions.free) == 0
			})
		})
	}
}

func TestSessionsAreCapped(t *testing.T) {
	t.Parallel()
	limits := defaultHTTPLimits
	limits.sessions = 1
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, limits)
	first := h.open(t, newClient())
	if _, err := newClient().Connect(t.Context(), h.transport(t, nil), &mcp.ClientSessionOptions{ProtocolVersion: handshakeProtocol}); err == nil {
		t.Error("a second session was opened")
	}
	if got := sourceNames(t, first); got != "db" {
		t.Errorf("the first session sees %q", got)
	}
	first.Close()
	eventually(t, "a free place", func() bool { return len(h.service.sessions.free) == 0 })
	response, err := h.post(t, t.Context(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	eventually(t, "releasing a request that opened no session", func() bool { return len(h.service.sessions.free) == 0 })
	h.open(t, newClient())
}

func TestForeignHostsAndOriginsAreRefused(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, defaultHTTPLimits)
	for name, header := range map[string]http.Header{
		"host":   {"Host": {"localhost.evil.com"}},
		"origin": {"Origin": {"https://evil.example"}},
	} {
		response, err := h.post(t, t.Context(), "{}", header)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("a foreign %s got %s", name, response.Status)
		}
	}
	proxied := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{AllowedOrigins: []string{"https://app.example"}}, defaultHTTPLimits)
	header := sessionlessHeader("tools/call", "query")
	header.Set("Host", "app.example")
	header.Set("Origin", "https://app.example")
	response, err := proxied.post(t, t.Context(), fmt.Sprintf(queryMessage, "limit", sessionlessMeta), header)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if body, err := io.ReadAll(response.Body); err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "1000") {
		t.Errorf("an allowed host got %s: %s (%v)", response.Status, body, err)
	}
}

func TestRootHeadersComeFirst(t *testing.T) {
	t.Parallel()
	named, rooted := workspaceWith(t, "named"), workspaceWith(t, "rooted")
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, defaultHTTPLimits)
	for _, name := range rootHeaders {
		session := attach(t, newClient(rooted), h.transport(t, http.Header{http.CanonicalHeaderKey(name): {"file://" + named}}))
		if got := sourceNames(t, session); got != "named" {
			t.Errorf("%s: sources are %q", name, got)
		}
	}
	session := attach(t, newClient(rooted), h.transport(t, http.Header{"X-Repo-Root": {t.TempDir()}}))
	if got := sourceNames(t, session); !strings.Contains(got, "supplied via headers") {
		t.Errorf("a header without a config: %q", got)
	}
}

func TestDisconnectingCancelsTheQuery(t *testing.T) {
	t.Parallel()
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"0"}}}`
	for name, tc := range map[string]struct {
		http config.HTTP
		meta string
	}{
		"in a session":                  {},
		"stateless, before 2026-07-28":  {http: config.HTTP{Stateless: true}},
		"stateless with JSON responses": {http: config.HTTP{Stateless: true, JSONResponse: true}},
		"on 2026-07-28":                 {meta: sessionlessMeta},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := serveHTTP(t, newFixture(t, oneSource()), tc.http, defaultHTTPLimits)
			header := http.Header{}
			switch {
			case tc.meta != "":
				header = sessionlessHeader("tools/call", "query")
			case !tc.http.Stateless:
				response, err := h.post(t, t.Context(), initialize, nil)
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				header.Set("Mcp-Session-Id", response.Header.Get("Mcp-Session-Id"))
			}
			ctx, disconnect := context.WithCancel(t.Context())
			go func() {
				if response, err := h.post(t, ctx, fmt.Sprintf(queryMessage, "wait", tc.meta), header); err == nil {
					_, _ = io.Copy(io.Discard, response.Body)
					response.Body.Close()
				}
			}()
			receive(t, h.source.started, "starting the query")
			disconnect()
			receive(t, h.source.stopped, "cancelling the query")
		})
	}
}

func callInBackground(t testing.TB, session *mcp.ClientSession) <-chan string {
	answers := make(chan string, 1)
	go func() {
		answer, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: toolQuery, Arguments: queryOf("wait")})
		if err != nil {
			answers <- err.Error()
			return
		}
		text, _ := answer.Content[0].(*mcp.TextContent)
		answers <- text.Text
	}()
	return answers
}

func TestShutdownFinishesRunningCalls(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, defaultHTTPLimits)
	session := h.open(t, newClient())
	answer := callInBackground(t, session)
	receive(t, h.source.started, "starting the query")
	h.stop()
	eventually(t, "refusing new connections", func() bool {
		conn, err := net.Dial("tcp", strings.TrimPrefix(h.base, "http://"))
		if err == nil {
			conn.Close()
		}
		return err != nil
	})
	select {
	case err := <-h.stopped:
		t.Fatalf("stopped before the call was done: %v", err)
	case <-h.source.stopped:
		t.Fatal("the running call was cancelled")
	case <-h.service.streams.open.Done():
		t.Fatal("the client lost its event stream before its answer")
	default:
	}
	close(h.source.finish)
	if got := receive(t, answer, "answering the call"); got != `"finished"` {
		t.Errorf("the call answered %q", got)
	}
	if err := receive(t, h.stopped, "stopping"); err != nil {
		t.Error(err)
	}
	if open := len(h.service.sessions.free); open != 0 {
		t.Errorf("%d sessions are still open", open)
	}
}

func TestShutdownCancelsCallsThatTakeTooLong(t *testing.T) {
	t.Parallel()
	limits := defaultHTTPLimits
	limits.shutdown = 50 * time.Millisecond
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, limits)
	callInBackground(t, h.open(t, newClient()))
	receive(t, h.source.started, "starting the query")
	h.stop()
	receive(t, h.source.stopped, "cancelling the query")
	if err := receive(t, h.stopped, "stopping"); err != nil {
		t.Error(err)
	}
}

func TestShutdownDoesNotWaitForIdleStreams(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{}, defaultHTTPLimits)
	h.open(t, newClient())
	listen := `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{}` + sessionlessMeta + `}}`
	response, err := h.post(t, t.Context(), listen, sessionlessHeader("subscriptions/listen", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("listening got %s: %s", response.Status, body)
	}
	h.stop()
	if err := receive(t, h.stopped, "stopping"); err != nil {
		t.Error(err)
	}
}

func TestHTTPRequestsAreBounded(t *testing.T) {
	t.Parallel()
	h := serveHTTP(t, newFixture(t, oneSource()), config.HTTP{Stateless: true}, defaultHTTPLimits)
	response, err := h.post(t, t.Context(), fmt.Sprintf(queryMessage, strings.Repeat("x", maxMessageBytes), ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversized request got %s", response.Status)
	}
}

func TestHTTPPaths(t *testing.T) {
	t.Parallel()
	service, err := newFixture(t, oneSource()).newHTTPService(config.HTTP{Path: "/{custom}"}, defaultHTTPLimits)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, "ok"},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/mcp", http.StatusNotFound, ""},
		{http.MethodGet, "/{custom}", http.StatusForbidden, ""},
		{http.MethodGet, "/{custom}/", http.StatusForbidden, ""},
	} {
		recorder := httptest.NewRecorder()
		service.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
		if recorder.Code != tc.status || tc.body != "" && recorder.Body.String() != tc.body {
			t.Errorf("%s %s: %d %q", tc.method, tc.path, recorder.Code, recorder.Body)
		}
	}
	if _, err := newFixture(t, nil).newHTTPService(config.HTTP{Path: "mcp"}, defaultHTTPLimits); err == nil {
		t.Error("accepted a path without a slash")
	}
}
