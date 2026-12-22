//go:build blackbox

package blackbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	statelessProtocol = "2026-07-28"

	headerSession       = "Mcp-Session-Id"
	headerProtocol      = "MCP-Protocol-Version"
	headerRepoRoot      = "X-Repo-Root"
	headerContentType   = "Content-Type"
	headerAccept        = "Accept"
	headerHost          = "Host"
	headerOrigin        = "Origin"
	headerAuthorization = "Authorization"
	headerAPIKey        = "Api-Key"
	headerMethod        = "Mcp-Method"
	headerName          = "Mcp-Name"
	headerRoots         = "X-Mcp-Roots"

	contentJSON = "application/json"
	contentSSE  = "text/event-stream"
	contentText = "text/plain"

	defaultMCPPath = "/mcp"
	healthPath     = "/healthz"
	maxErrorBody   = 4096
	startDeadline  = 10 * time.Second
	pollInterval   = 20 * time.Millisecond
)

type httpServer struct{ base string }

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen(networkTCP, anyLoopbackPort)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func startHTTP(t *testing.T, l launch, address string) httpServer {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	cmd, stderr := l.command(t, ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		stop()
		<-exited
		stderr.logOnFailure(t)
	})
	server := httpServer{base: "http://" + address}
	for deadline := time.Now().Add(startDeadline); time.Now().Before(deadline); time.Sleep(pollInterval) {
		response, err := http.Get(server.base + healthPath)
		if err != nil {
			continue
		}
		response.Body.Close()
		return server
	}
	t.Fatalf("no HTTP server on %s within %s:\n%s", address, startDeadline, stderr)
	return httpServer{}
}

func serveHTTP(t *testing.T, l launch) httpServer {
	t.Helper()
	address := freeAddress(t)
	l.args = append(l.args, flagTransport, transportHTTP, flagHTTPAddr, address)
	return startHTTP(t, l, address)
}

type endpoint struct {
	url    string
	header http.Header
}

func (e endpoint) post(m outgoing, extra http.Header) (*http.Response, error) {
	body, err := encode(m)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequest(http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set(headerContentType, contentJSON)
	request.Header.Set(headerAccept, contentJSON+", "+contentSSE)
	maps.Copy(request.Header, e.header)
	maps.Copy(request.Header, extra)
	if host := request.Header.Get(headerHost); host != "" {
		request.Host = host
	}
	client := http.Client{Timeout: requestDeadline}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("post %s: %w", m.Method, err)
	}
	return response, nil
}

// messages yields every JSON-RPC message of a JSON or event-stream body until yield returns false.
func messages(response *http.Response, yield func(incoming) (bool, error)) error {
	if strings.HasPrefix(response.Header.Get(headerContentType), contentJSON) {
		var m incoming
		if err := json.UnmarshalRead(response.Body, &m); err != nil {
			return fmt.Errorf("decode the response: %w", err)
		}
		_, err := yield(m)
		return err
	}
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(nil, maxLine)
	for lines.Scan() {
		data, isData := strings.CutPrefix(lines.Text(), "data:")
		if !isData || strings.TrimSpace(data) == "" {
			continue
		}
		var m incoming
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			return fmt.Errorf("decode the event %.200q: %w", data, err)
		}
		more, err := yield(m)
		if err != nil || !more {
			return err
		}
	}
	return lines.Err()
}

func readAnswer(response *http.Response, request outgoing, serve func(incoming) error) (incoming, error) {
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(response.Body, maxErrorBody))
		return incoming{}, errors.Join(fmt.Errorf("%s answered HTTP %s: %s", request.Method, response.Status, body), err)
	}
	var answer *incoming
	err := messages(response, func(m incoming) (bool, error) {
		if m.answers(request) {
			answer = &m
			return false, nil
		}
		if m.isRequest() {
			return true, serve(m)
		}
		return true, nil
	})
	if err != nil {
		return incoming{}, err
	}
	if answer == nil {
		return incoming{}, fmt.Errorf("the response stream of %s ended without an answer", request.Method)
	}
	return *answer, nil
}

// sessionHTTP is a client below protocol 2026-07-28, which the server may ask for its roots.
type sessionHTTP struct {
	endpoint
	client *workspace
}

func (s httpServer) connect(t *testing.T, client *workspace, header http.Header) *session {
	t.Helper()
	all := http.Header{}
	maps.Copy(all, header)
	link := &sessionHTTP{endpoint{url: s.base + defaultMCPPath, header: all}, client}
	opened := &session{transport: link}
	if err := opened.initialize(client); err != nil {
		t.Fatal(err)
	}
	if link.header.Get(headerSession) != "" {
		link.listen(t)
	}
	return opened
}

// listen keeps the stream open on which a server may send requests outside any call.
func (h *sessionHTTP) listen(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	request.Header = h.header.Clone()
	request.Header.Set(headerAccept, contentSSE)
	opened, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		if err := h.follow(request, opened); err != nil && ctx.Err() == nil {
			t.Errorf("event stream: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-opened:
	case <-done:
	}
}

func (h *sessionHTTP) follow(request *http.Request, opened chan<- struct{}) error {
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("got HTTP %s", response.Status)
	}
	close(opened)
	return messages(response, func(m incoming) (bool, error) {
		if m.isRequest() {
			return true, h.respond(m)
		}
		return true, nil
	})
}

func (h *sessionHTTP) respond(request incoming) error {
	answer, err := h.client.answer(request)
	if err != nil {
		return err
	}
	return h.notify(answer)
}

func (h *sessionHTTP) notify(m outgoing) error {
	response, err := h.post(m, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return fmt.Errorf("a message without an answer got HTTP %s, want 202", response.Status)
	}
	return nil
}

func (h *sessionHTTP) roundTrip(request outgoing) (incoming, error) {
	response, err := h.post(request, nil)
	if err != nil {
		return incoming{}, err
	}
	if id := response.Header.Get(headerSession); id != "" {
		h.header.Set(headerSession, id)
	}
	answer, err := readAnswer(response, request, h.respond)
	if err == nil && request.Method == methodInitialize {
		h.header.Set(headerProtocol, sessionProtocol)
	}
	return answer, err
}

// statelessHTTP is a client on protocol 2026-07-28: no handshake, no session, everything in each request.
type statelessHTTP struct{ endpoint }

func (s httpServer) stateless(header http.Header) *session {
	return &session{transport: statelessHTTP{endpoint{url: s.base + defaultMCPPath, header: header}}}
}

func (h statelessHTTP) notify(m outgoing) error {
	return fmt.Errorf("protocol %s has no notification %s", statelessProtocol, m.Method)
}

func (h statelessHTTP) roundTrip(request outgoing) (incoming, error) {
	request.Params = with(request.Params, "_meta", object{
		"io.modelcontextprotocol/protocolVersion":    statelessProtocol,
		"io.modelcontextprotocol/clientCapabilities": object{},
	})
	header := http.Header{}
	header.Set(headerProtocol, statelessProtocol)
	header.Set(headerMethod, request.Method)
	if name, named := request.Params["name"].(string); named {
		header.Set(headerName, name)
	}
	response, err := h.post(request, header)
	if err != nil {
		return incoming{}, err
	}
	return readAnswer(response, request, func(m incoming) error {
		return fmt.Errorf("the server sent %s to a client that may not be asked", m.Method)
	})
}
