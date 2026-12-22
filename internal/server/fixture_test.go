package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	handshakeProtocol = "2025-06-18"
	testDeadline      = 10 * time.Second
)

// fakeSource does what the query text says.
type fakeSource struct {
	started chan struct{}
	finish  chan struct{}
	stopped chan error
	closed  chan struct{}
}

func newFakeSource() *fakeSource {
	return &fakeSource{
		started: make(chan struct{}, 100),
		finish:  make(chan struct{}),
		stopped: make(chan error, 100),
		closed:  make(chan struct{}),
	}
}

func (f *fakeSource) Ping(context.Context) error { return nil }

func (f *fakeSource) Close() error {
	close(f.closed)
	return nil
}

func (f *fakeSource) Execute(ctx context.Context, req source.Request, out *result.Encoder) error {
	return f.Query(ctx, req, out)
}

func (f *fakeSource) Schema(_ context.Context, database, table string, out *result.Encoder) error {
	out.BeginObject()
	out.Key("database")
	out.String(database)
	out.Key("table")
	out.String(table)
	out.EndObject()
	return nil
}

func (f *fakeSource) Query(ctx context.Context, req source.Request, out *result.Encoder) error {
	var query string
	if err := json.Unmarshal(req.Query, &query); err != nil {
		return err
	}
	switch query {
	case "limit":
		out.Int(int64(req.Limit))
	case "email":
		out.String("write to a@b.co")
	case "table":
		out.BeginTable([]string{"id", "name", "note"})
		for id := range 1000 {
			out.BeginRow()
			out.Int(int64(id))
			out.String("a widget")
			out.String("a note about the widget")
			out.EndRow()
		}
		out.EndTable(false)
	case "long":
		out.BeginObject()
		out.Key("text")
		out.String(strings.Repeat("x", 3*result.MaxCellChars))
		out.EndObject()
	case "fail":
		return errors.New("duplicate key a@b.co")
	case "panic":
		panic("the row of a@b.co")
	case "wait":
		f.started <- struct{}{}
		select {
		case <-f.finish:
			out.String("finished")
		case <-ctx.Done():
			f.stopped <- context.Cause(ctx)
			return ctx.Err()
		}
	default:
		return errors.New("unknown query " + query)
	}
	return nil
}

type syncBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

type fixture struct {
	*Server
	source   *fakeSource
	logged   *syncBuffer
	resolver *registry.Resolver
}

func newFixture(t testing.TB, global *config.Config) fixture {
	t.Helper()
	f := fixture{source: newFakeSource(), logged: &syncBuffer{}}
	log := slog.New(slog.NewTextHandler(f.logged, nil))
	loader, err := config.NewLoader(config.Environment{
		Lookup:    func(string) (string, bool) { return "", false },
		List:      func() []string { return nil },
		HomeDir:   func() (string, error) { return "", errors.New("no home") },
		ConfigDir: func() (string, error) { return "", errors.New("no config directory") },
	}, log, false)
	if err != nil {
		t.Fatal(err)
	}
	f.resolver = registry.NewResolver(global, loader, func(string, config.Source) (source.Source, error) { return f.source, nil }, log)
	f.Server = New(f.resolver, "1.2.3", log)
	return f
}

func globalConfig(sources map[string]config.Source) *config.Config {
	return &config.Config{Sources: sources}
}

func oneSource() *config.Config {
	return globalConfig(map[string]config.Source{"db": {Engine: config.SQLite}})
}

func workspaceWith(t testing.TB, source string) string {
	t.Helper()
	dir := t.TempDir()
	text := `{"sources":{"` + source + `":{"engine":"sqlite","path":"x.db"}}}`
	if err := os.WriteFile(filepath.Join(dir, config.WorkspaceFileName), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newClient(roots ...string) *mcp.Client {
	options := &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}
	if roots != nil {
		options.Capabilities.RootsV2 = &mcp.RootCapabilities{ListChanged: true} //nolint:staticcheck // older clients still offer roots
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, options)
	for _, dir := range roots {
		client.AddRoots(&mcp.Root{URI: "file://" + dir, Name: dir}) //nolint:staticcheck // older clients still offer roots
	}
	return client
}

func attach(t testing.TB, client *mcp.Client, transport mcp.Transport) *mcp.ClientSession {
	t.Helper()
	session, err := client.Connect(t.Context(), transport, &mcp.ClientSessionOptions{ProtocolVersion: handshakeProtocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func (f fixture) connect(t testing.TB, client *mcp.Client, workdirs ...string) *mcp.ClientSession {
	t.Helper()
	near, far := mcp.NewInMemoryTransports()
	if _, err := f.newSession(workdirs).Connect(t.Context(), far, nil); err != nil {
		t.Fatal(err)
	}
	return attach(t, client, near)
}

type arguments = map[string]any

func queryOf(text string) arguments { return arguments{"source": "db", "query": text} }

func call(t testing.TB, session *mcp.ClientSession, tool string, args any) (text string, answer *mcp.CallToolResult) {
	t.Helper()
	answer, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	content, ok := answer.Content[0].(*mcp.TextContent)
	if !ok || len(answer.Content) != 1 {
		t.Fatalf("%s answered with %v", tool, answer.Content)
	}
	return content.Text, answer
}

func sourceNames(t testing.TB, session *mcp.ClientSession) string {
	t.Helper()
	text, answer := call(t, session, toolListSources, nil)
	if answer.IsError {
		return text
	}
	var listing struct {
		Sources []struct {
			Name string `json:"name"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(text), &listing); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, listed := range listing.Sources {
		names = append(names, listed.Name)
	}
	return strings.Join(names, " ")
}

func storedID(t testing.TB, session *mcp.ClientSession) string {
	t.Helper()
	text, _ := call(t, session, toolQuery, queryOf("long"))
	_, rest, _ := strings.Cut(text, `\"id\":\"`)
	id, _, found := strings.Cut(rest, `\"`)
	if !found {
		t.Fatalf("no marker in %.700s", text)
	}
	return id
}

func receive[T any](t testing.TB, from <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(testDeadline):
		t.Fatalf("%s did not happen within %s", what, testDeadline)
		panic("unreachable")
	}
}

func eventually(t testing.TB, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(testDeadline); !holds(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s", what, testDeadline)
		}
	}
}
