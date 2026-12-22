//go:build parity

package parity

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const issueSharedRoots = 31

func workspaceWith(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, workspaceConfig), named(name))
	return dir
}

func repoRoot(value string) http.Header {
	header := http.Header{}
	header.Set(headerRepoRoot, value)
	return header
}

func TestHTTPWorkspace(t *testing.T) {
	t.Parallel()
	server := serveHTTP(t, serve())
	workspace, other, bare := workspaceWith(t, "proj"), workspaceWith(t, "other"), t.TempDir()
	lists := func(name string, header http.Header, sources ...string) check {
		return check{name: name, run: func() error { return server.stateless(header).lists(sources...) }}
	}
	refuses := func(name string, header http.Header, mentions ...string) check {
		return server.stateless(header).refuses(name, toolListSources, object{}, mentions...)
	}
	runChecks(
		t,
		lists("X-Repo-Root", repoRoot(workspace), "proj"),
		lists("X-Repo-Root as a file URI", repoRoot("file://"+workspace), "proj"),
		lists("the first of several roots with a config", repoRoot(bare+", "+other+","+workspace), "other"),
		lists(headerRoots, http.Header{headerRoots: {workspace}}, "proj"),
		refuses("a root without a config", repoRoot(bare), workspaceConfig),
		refuses("no header", nil, "no sources configured"),
		check{name: "a session client sends the header too", run: func() error {
			return server.connect(t, nil, repoRoot(workspace)).lists("proj")
		}},
		check{name: "the header beats the client's roots", run: func() error {
			return server.connect(t, newWorkspace(other), repoRoot(workspace)).lists("proj")
		}},
	)
}

func TestHTTPWorkspaceIgnoresTheServersDirectory(t *testing.T) {
	t.Parallel()
	server := serveHTTP(t, serve(flagConfig, writeConfig(t, named("global"))).in(workspaceWith(t, "server")))
	runChecks(t, check{name: "falls back to the global config", run: func() error { return server.stateless(nil).lists("global") }})
}

func TestHTTPRoots(t *testing.T) {
	t.Parallel()
	server := serveHTTP(t, serve())
	first, second := newWorkspace(workspaceWith(t, "first")), newWorkspace(workspaceWith(t, "second"))
	a, b := server.connect(t, first, nil), server.connect(t, second, nil)
	runChecks(
		t,
		check{name: "a client is asked for its roots", run: func() error { return a.lists("first") }},
		check{name: "a second client gets its own sources", issue: issueSharedRoots, run: func() error { return b.lists("second") }},
		b.refuses("a second client cannot query the first one's source", toolQuery, onSource("first", "SELECT 1"), "unknown source").forIssue(issueSharedRoots),
		check{name: "two clients at once each get their own sources", issue: issueSharedRoots, run: func() error {
			return concurrently(
				func() error { return a.lists("first") },
				func() error { return b.lists("second") },
			)
		}},
		check{name: "roots/list_changed asks again", run: func() error {
			first.move(workspaceWith(t, "moved"))
			if err := a.notify(outgoing{JSONRPC: jsonrpcVersion, Method: methodRootsChanged}); err != nil {
				return err
			}
			return eventually(func() error { return a.lists("moved") })
		}},
	)
}

func concurrently(tasks ...func() error) error {
	results := make([]error, len(tasks))
	var all sync.WaitGroup
	for i, task := range tasks {
		all.Go(func() { results[i] = task() })
	}
	all.Wait()
	return errors.Join(results...)
}

func (s httpServer) get(path string) (int, string, error) {
	response, err := http.Get(s.base + path)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, string(body), err
}

func TestHTTPHealth(t *testing.T) {
	t.Parallel()
	server := serveHTTP(t, serve())
	status, body, err := server.get(healthPath)
	if err != nil || status != http.StatusOK || body != "ok" {
		t.Errorf("/healthz answered %d %q %v", status, body, err)
	}
	if status, _, err := server.get("/elsewhere"); err != nil || status != http.StatusNotFound {
		t.Errorf("/elsewhere answered %d %v, want 404", status, err)
	}
}

func TestHTTPConfig(t *testing.T) {
	t.Parallel()
	address := freeAddress(t)
	config := with(named("db"), "http", object{"addr": address, "path": "/custom"})
	server := startHTTP(t, serve(flagTransportShort, transportHTTP, flagConfig, writeConfig(t, config)), address)
	s := &session{transport: statelessHTTP{endpoint{url: server.base + "/custom"}}}
	runChecks(
		t,
		check{name: "http.addr and http.path", run: func() error { return s.lists("db") }},
		check{name: "nothing is served at the default path", run: func() error {
			response, err := endpoint{url: server.base + defaultMCPPath}.post(outgoing{JSONRPC: jsonrpcVersion, Method: methodInitialized}, nil)
			if err != nil {
				return err
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusNotFound {
				return mismatchf("got HTTP %s, want 404", response.Status)
			}
			return nil
		}},
	)
}

// admission checks whether a request from the given Host and Origin reaches the tools.
func admission(name string, server httpServer, header http.Header, allowed bool) check {
	return check{name: name, run: func() error {
		link := statelessHTTP{endpoint{url: server.base + defaultMCPPath, header: header}}
		err := (&session{transport: link}).lists("db")
		if allowed {
			return err
		}
		if err == nil {
			return mismatchf("the request was served")
		}
		if _, refused := errors.AsType[mismatch](err); !refused || !strings.Contains(err.Error(), "HTTP 403") {
			return errors.Join(mismatchf("want HTTP 403"), err)
		}
		return nil
	}}
}

func TestHTTPOrigins(t *testing.T) {
	t.Parallel()
	from := func(host, origin string) http.Header {
		header := http.Header{}
		if host != "" {
			header.Set(headerHost, host)
		}
		if origin != "" {
			header.Set(headerOrigin, origin)
		}
		return header
	}
	start := func(t *testing.T, origins ...string) httpServer {
		t.Helper()
		return serveHTTP(t, serve(flagConfig, writeConfig(t, with(named("db"), "http", object{"allowed_origins": origins}))))
	}
	t.Run("default", func(t *testing.T) {
		t.Parallel()
		server := start(t)
		runChecks(
			t,
			admission("localhost", server, from("localhost:7100", ""), true),
			admission("a foreign Host is refused", server, from("evil.example", ""), false),
		)
	})
	t.Run("listed", func(t *testing.T) {
		t.Parallel()
		server := start(t, "https://app.example")
		runChecks(
			t,
			admission("localhost", server, from("", ""), true),
			admission("the listed origin and host", server, from("app.example", "https://app.example"), true),
			admission("a foreign Host is refused", server, from("evil.example", ""), false),
			admission("a foreign Origin is refused", server, from("", "https://evil.example"), false),
		)
	})
	t.Run("any", func(t *testing.T) {
		t.Parallel()
		runChecks(t, admission("a foreign Host and Origin", start(t, "*"), from("evil.example", "https://evil.example"), true))
	})
}

func TestHTTPSessions(t *testing.T) {
	t.Parallel()
	var client *workspace
	initialize := outgoing{JSONRPC: jsonrpcVersion, ID: raw("1"), Method: methodInitialize, Params: client.handshake()}
	for _, tc := range []struct {
		name, contentType string
		http              object
		hasSession        bool
	}{
		{"by default", contentSSE, object{}, true},
		{"stateless", contentSSE, object{"stateless": true}, false},
		{"stateless with json_response", contentJSON, object{"stateless": true, "json_response": true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := serveHTTP(t, serve(flagConfig, writeConfig(t, with(named("db"), "http", tc.http))))
			response, err := endpoint{url: server.base + defaultMCPPath}.post(initialize, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if got := response.Header.Get(headerContentType); !strings.HasPrefix(got, tc.contentType) {
				t.Errorf("Content-Type is %q, want %q", got, tc.contentType)
			}
			if got := response.Header.Get(headerSession) != ""; got != tc.hasSession {
				t.Errorf("a session id was sent: %t, want %t", got, tc.hasSession)
			}
			if err := server.connect(t, nil, nil).lists("db"); err != nil {
				t.Errorf("a session client: %v", err)
			}
			if err := server.stateless(nil).lists("db"); err != nil {
				t.Errorf("a stateless client: %v", err)
			}
		})
	}
}
