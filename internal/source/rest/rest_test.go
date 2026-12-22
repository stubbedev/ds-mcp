package rest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

type network struct {
	reroute string
	dialed  atomic.Value
	dials   atomic.Int32
	closed  atomic.Bool
}

func (n *network) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	n.dialed.Store(address)
	n.dials.Add(1)
	if n.reroute != "" {
		address = n.reroute
	}
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

func (n *network) Close() error {
	n.closed.Store(true)
	return nil
}

func open(t testing.TB, cfg config.Source, dialer *network) *Source {
	t.Helper()
	src, err := New(cfg, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := src.Close(); err != nil {
			t.Error(err)
		}
	})
	return src
}

func serve(t testing.TB, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func answering(mediaType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", mediaType)
		fmt.Fprint(w, body)
	}
}

func rules(columns ...string) result.Redactor {
	return pii.New(config.PIIRules{Columns: columns, Detectors: config.Detectors, Mode: config.PIIRedact})
}

func finished(redactor result.Redactor, write func(*result.Encoder) error) (string, error) {
	out := result.New(redactor)
	defer out.Release()
	if err := write(out); err != nil {
		return "", err
	}
	value, err := out.Finish(result.NewStore())
	return string(value), err
}

type run func(context.Context, source.Request, *result.Encoder) error

func ask(ctx context.Context, run run, redactor result.Redactor, query string) (string, error) {
	return finished(redactor, func(out *result.Encoder) error {
		return run(ctx, source.Request{Query: jsontext.Value(query), Limit: 1000}, out)
	})
}

func document(t testing.TB, method, path string) string {
	t.Helper()
	text, err := json.Marshal(map[string]string{"method": method, "path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func mentions(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one that mentions %q", wanted)
	}
	for _, text := range wanted {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("error %q does not mention %q", err, text)
		}
	}
}

func TestRequestsOnTheWire(t *testing.T) {
	t.Parallel()
	type seen struct{ method, uri, authorization, apiKey, mediaType, accept, body string }
	requests := make(chan seen, 1)
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- seen{r.Method, r.RequestURI, r.Header.Get("Authorization"), r.Header.Get("Api-Key"), r.Header.Get("Content-Type"), r.Header.Get("Accept"), string(body)}
		answering("application/json", `{"ok":true}`)(w, r)
	})
	host := strings.TrimPrefix(server.URL, "http://")
	basic := func(user, password string) string {
		r := http.Request{Header: http.Header{}}
		r.SetBasicAuth(user, password)
		return r.Header.Get("Authorization")
	}
	const get = `{"path":"/i/_search?size=1"}`
	plain := config.Source{Engine: config.Elasticsearch, DSN: server.URL}
	for _, test := range []struct {
		name  string
		cfg   config.Source
		query string
		want  seen
	}{
		{"default method", plain, get, seen{method: "GET", uri: "/i/_search?size=1"}},
		{"lower case method, no slash", plain, `{"method":"head","path":"i"}`, seen{method: "HEAD", uri: "/i"}},
		{"stringified request", plain, `"{\"path\":\"/i\"}"`, seen{method: "GET", uri: "/i"}},
		{"null body", plain, `{"path":"/i","body":null}`, seen{method: "GET", uri: "/i"}},
		{"body", plain, `{"method":"POST","path":"/i/_search","body":{"n":12345678901234567890}}`, seen{method: "POST", uri: "/i/_search", mediaType: "application/json", body: `{"n":12345678901234567890}`}},
		{"stringified body", plain, `{"method":"POST","path":"/i/_search","body":"{\"size\":1}"}`, seen{method: "POST", uri: "/i/_search", mediaType: "application/json", body: `{"size":1}`}},
		{"lines", plain, `{"method":"POST","path":"/_msearch","body":"{}\n{\"size\":1}"}`, seen{method: "POST", uri: "/_msearch", mediaType: "application/x-ndjson", body: "{}\n{\"size\":1}\n"}},
		{"special characters", plain, `{"path":"/logs-*/_doc/a b%2Fc%3Fd+é%25?q=x y%26z&pretty"}`, seen{method: "GET", uri: "/logs-*/_doc/a%20b%2Fc%3Fd%2B%C3%A9%25?pretty=&q=x+y%26z"}},
		{"key", config.Source{Engine: config.OpenSearch, DSN: "http://u:p@" + host, APIKey: "k"}, get, seen{method: "GET", uri: "/i/_search?size=1", authorization: "ApiKey k"}},
		{"qdrant key", config.Source{Engine: config.Qdrant, DSN: server.URL, APIKey: "k"}, get, seen{method: "GET", uri: "/i/_search?size=1", apiKey: "k"}},
		{"dsn login and prefix", config.Source{Engine: config.Qdrant, DSN: "http://u:p%40%2F@" + host + "/pre%20fix/x/"}, get, seen{method: "GET", uri: "/pre%20fix/x/i/_search?size=1", authorization: basic("u", "p@/")}},
		{"fields override the dsn login", config.Source{Engine: config.Elasticsearch, DSN: "http://u:p@" + host, User: "me", Password: "s:/@"}, get, seen{method: "GET", uri: "/i/_search?size=1", authorization: basic("me", "s:/@")}},
	} {
		src := open(t, test.cfg, &network{})
		if _, err := ask(t.Context(), src.Query, nil, test.query); err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		if got := <-requests; got != test.want {
			t.Errorf("%s:\n got %+v\nwant %+v", test.name, got, test.want)
		}
	}
	src := open(t, config.Source{Engine: config.Elasticsearch, DSN: server.URL + "/prefix"}, &network{})
	if err := src.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got.uri != "/prefix/" {
		t.Errorf("ping asked for %s", got.uri)
	}
	if _, err := ask(t.Context(), src.Query, rules("x"), get); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got.accept != "application/json" {
		t.Errorf("a redacting source accepts %q", got.accept)
	}
}

func TestRefusedBeforeConnecting(t *testing.T) {
	t.Parallel()
	dialer := &network{}
	src := open(t, config.Source{Engine: config.Elasticsearch}, dialer)
	for _, test := range []struct{ query, mention string }{
		{`[1]`, "request document"},
		{`"GET /"`, "request document"},
		{`{"method":"GET"}`, "path"},
		{`{"path":1}`, "path"},
		{`{"method":1,"path":"/"}`, "method"},
		{`{"method":null,"path":"/"}`, "method"},
		{`{"method":"CONNECT","path":"/"}`, "CONNECT"},
		{`{"path":"/","headers":{}}`, "headers"},
		{`{"path":"/","path":"/x"}`, "path"},
		{`{"path":"/../x"}`, "above its root"},
		{`{"method":"POST","path":"/i/_search","body":"text"}`, "body"},
		{`{"method":"POST","path":"/i/_doc","body":{}}`, "POST /i/_doc is not a read; use execute"},
	} {
		_, err := ask(t.Context(), src.Query, nil, test.query)
		mentions(t, err, test.mention)
	}
	if dialer.dialed.Load() != nil {
		t.Error("a refused request reached the network")
	}
}

func TestResponses(t *testing.T) {
	t.Parallel()
	const gibibyte = 1 << 30
	big := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		packed := gzip.NewWriter(w)
		block := bytes.Repeat([]byte(" "), 1<<20)
		for range gibibyte / len(block) {
			if _, err := packed.Write(block); err != nil {
				return
			}
		}
	}
	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
		want    string
		errors  []string
	}{
		{name: "json", handler: answering("application/json", `{"a":1}`), want: `{"a":1}`},
		{name: "vendor json", handler: answering("application/vnd.elasticsearch+json;compatible-with=8", `[1,2]`), want: `[1,2]`},
		{name: "mislabelled json", handler: answering("text/plain", ` {"a":1}`), want: `{"a":1}`},
		{name: "text", handler: answering("text/plain; charset=UTF-8", "epoch green\n"), want: `"epoch green\n"`},
		{name: "a number as text", handler: answering("text/plain", "2\n"), want: `"2\n"`},
		{name: "empty", handler: answering("application/json", ""), want: `""`},
		{name: "gzip", handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			packed := gzip.NewWriter(w)
			fmt.Fprint(packed, `{"packed":true}`)
			packed.Close()
		}, want: `{"packed":true}`},
		{name: "broken json", handler: answering("application/json", `{"a":`), errors: []string{"read the elasticsearch response"}},
		{name: "too large", handler: big, errors: []string{"32 MiB", "_source"}},
		{name: "json error", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"index_not_found_exception"}`)
		}, errors: []string{`elasticsearch 404 Not Found: {"error":"index_not_found_exception"}`}},
		{name: "text error", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, strings.Repeat("upstream is asleep ", 1000))
		}, errors: []string{"elasticsearch 502 Bad Gateway: upstream is asleep", "[cut after 8192 bytes]"}},
	} {
		server := serve(t, test.handler)
		src := open(t, config.Source{Engine: config.Elasticsearch, DSN: server.URL}, &network{})
		got, err := ask(t.Context(), src.Query, nil, `{"path":"/i"}`)
		if test.errors != nil {
			mentions(t, err, test.errors...)
			continue
		}
		if err != nil || got != test.want {
			t.Errorf("%s: %s, %v; want %s", test.name, got, err, test.want)
		}
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	t.Parallel()
	other := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") })
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(other.URL, "//", "//u:secret@", 1), http.StatusTemporaryRedirect)
	})
	src := open(t, config.Source{Engine: config.Elasticsearch, DSN: server.URL, User: "u", Password: "p"}, &network{})
	_, err := ask(t.Context(), src.Query, nil, `{"path":"/i"}`)
	mentions(t, err, "307", "not followed")
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the error shows a password: %v", err)
	}
}

func TestRedaction(t *testing.T) {
	t.Parallel()
	const sql = `{"method":"POST","path":"/_sql","body":{"query":"SELECT 1","columnar":"true"}}`
	for _, test := range []struct {
		name, query, body, want, refused string
	}{
		{name: "column objects", query: sql, body: `{"columns":[{"name":"id","type":"integer"},{"name":"password","type":"keyword"}],"rows":[[1,"hunter2"]]}`, want: `{"columns":[{"name":"id","type":"integer"},{"name":"password","type":"keyword"}],"rows":[[1,"[redacted]"]]}`},
		{name: "columnar", query: sql, body: `{"columns":[{"name":"password","type":"keyword"}],"values":[["hunter2"]]}`, refused: "columnar"},
		{name: "columnar without columns", query: sql, body: `{"values":[["hunter2"]]}`, refused: "columnar"},
		{name: "cursor page", query: sql, body: `{"rows":[["hunter2"]],"cursor":"x"}`, refused: "fetch_size"},
		{name: "nameless columns", query: sql, body: `{"columns":[{"type":"keyword"}],"rows":[["hunter2"]]}`, refused: "filter_path"},
		{name: "ppl", query: `{"method":"POST","path":"/_plugins/_ppl","body":{}}`, body: `{"schema":[{"name":"password"}],"datarows":[["hunter2"]]}`, refused: "position"},
		{name: "csv", query: `{"method":"POST","path":"/_sql?format=csv","body":{}}`, body: `never sent`, refused: "format=csv"},
		{name: "a second format", query: `{"path":"/i?format=json&format=yaml"}`, body: `never sent`, refused: "format=yaml"},
		{name: "json format", query: `{"path":"/i?format=JSON"}`, body: `{"password":"hunter2"}`, want: `{"password":"[redacted]"}`},
		{name: "a stored document", query: `{"path":"/i/_source/1"}`, body: `{"rows":[1],"password":"hunter2"}`, want: `{"rows":[1],"password":"[redacted]"}`},
		{name: "a column of one index", query: `{"path":"/other,people/_search"}`, body: `{"note":"hunter2"}`, want: `{"note":"[redacted]"}`},
		{name: "a column of another index", query: `{"path":"/other/_search"}`, body: `{"note":"fine"}`, want: `{"note":"fine"}`},
		{name: "text", query: `{"path":"/_cat/x"}`, body: "a@b.co", want: `"[redacted]"`},
	} {
		server := serve(t, answering("", test.body))
		src := open(t, config.Source{Engine: config.OpenSearch, DSN: server.URL}, &network{})
		got, err := ask(t.Context(), src.Execute, rules("password", "people.note"), test.query)
		if test.refused != "" {
			mentions(t, err, test.refused)
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%s: the error leaks: %v", test.name, err)
			}
			continue
		}
		if err != nil || got != test.want {
			t.Errorf("%s: %s, %v; want %s", test.name, got, err, test.want)
		}
	}
}

func TestSchema(t *testing.T) {
	t.Parallel()
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		answering("application/json", `{"uri":"`+r.RequestURI+`"}`)(w, r)
	})
	for _, test := range []struct {
		engine config.Engine
		table  string
		want   string
	}{
		{config.Elasticsearch, "", `{"engine":"elasticsearch","indices":{"uri":"/_cat/indices?format=json&h=index%2Chealth%2Cstatus%2Cdocs.count%2Cstore.size"}}`},
		{config.OpenSearch, "people", `{"engine":"opensearch","index":"people","detail":{"uri":"/people/_mapping"}}`},
		{config.Elasticsearch, "<l-{now/d}>?x#y", `{"engine":"elasticsearch","index":"<l-{now/d}>?x#y","detail":{"uri":"/%3Cl-%7Bnow%2Fd%7D%3E%3Fx%23y/_mapping"}}`},
		{config.Qdrant, "", `{"engine":"qdrant","collections":{"uri":"/collections"}}`},
		{config.Qdrant, "my people", `{"engine":"qdrant","collection":"my people","detail":{"uri":"/collections/my%20people"}}`},
	} {
		src := open(t, config.Source{Engine: test.engine, DSN: server.URL}, &network{})
		got, err := finished(nil, func(out *result.Encoder) error { return src.Schema(t.Context(), "", test.table, out) })
		if err != nil || got != test.want {
			t.Errorf("%s %q:\n got %s, %v\nwant %s", test.engine, test.table, got, err, test.want)
		}
	}
	for _, test := range []struct {
		engine config.Engine
		table  string
	}{
		{config.Qdrant, ".."}, {config.Qdrant, "a/points"}, {config.Elasticsearch, "."}, {config.Elasticsearch, "a/../b"}, {config.Elasticsearch, "a/_doc"}, {config.Elasticsearch, "%2e%2e"},
	} {
		src := open(t, config.Source{Engine: test.engine, DSN: server.URL}, &network{})
		if got, err := finished(nil, func(out *result.Encoder) error { return src.Schema(t.Context(), "", test.table, out) }); err == nil {
			t.Errorf("%s described %q: %s", test.engine, test.table, got)
		}
	}
}

func TestEndpoint(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		cfg    config.Source
		dialed string
	}{
		{config.Source{Engine: config.Elasticsearch}, "127.0.0.1:9200"},
		{config.Source{Engine: config.Qdrant, Host: "db", Port: 1234}, "db:1234"},
		{config.Source{Engine: config.Qdrant, Host: "::1"}, "[::1]:6333"},
		{config.Source{Engine: config.OpenSearch, DSN: "http://db.internal"}, "db.internal:80"},
		{config.Source{Engine: config.OpenSearch, DSN: "http://db.internal:9201/x"}, "db.internal:9201"},
	} {
		server := serve(t, answering("text/plain", "ok"))
		dialer := &network{reroute: strings.TrimPrefix(server.URL, "http://")}
		test.cfg.SSH = &config.SSH{}
		if err := open(t, test.cfg, dialer).Ping(t.Context()); err != nil {
			t.Error(err)
		}
		if got := dialer.dialed.Load(); got != test.dialed {
			t.Errorf("dialed %v, want %s", got, test.dialed)
		}
	}
	for _, dsn := range []string{"http://u:hunter2@h:port", "http://u:hunter2@h:99999", "es://u:hunter2@h", "http://u:hunter2@h/?q=1", "http://u:hunter2@h/#f", "http://u:hunter2@h/a//b", "http://u:hunter2@h/../b"} {
		_, err := New(config.Source{Engine: config.Elasticsearch, DSN: dsn}, &network{})
		mentions(t, err, "elasticsearch dsn")
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
	if _, err := New(config.Source{Engine: config.Redis}, &network{}); err == nil {
		t.Error("redis was accepted")
	}
}

func TestTLSVerifiesTheOriginalHost(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(answering("application/json", `{}`))
	t.Cleanup(server.Close)
	for host, trusted := range map[string]bool{"example.com": true, "elsewhere.test": false} {
		dialer := &network{reroute: server.Listener.Addr().String()}
		src := open(t, config.Source{Engine: config.Elasticsearch, DSN: "https://" + host, SSH: &config.SSH{}}, dialer)
		src.client.transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		err := src.Ping(t.Context())
		if trusted && err != nil {
			t.Error(err)
		}
		if !trusted {
			mentions(t, err, host)
		}
		if got := dialer.dialed.Load(); got != host+":443" {
			t.Errorf("dialed %v", got)
		}
	}
}

func TestProxyNeverBypassesTheDialer(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		cfg     config.Source
		proxied bool
	}{
		"direct": {config.Source{}, true},
		"ssh":    {config.Source{SSH: &config.SSH{}}, false},
		"docker": {config.Source{Docker: &config.Docker{}}, false},
	} {
		if got := newTransport(test.cfg, &network{}).Proxy != nil; got != test.proxied {
			t.Errorf("%s uses the proxy of the environment: %v", name, got)
		}
	}
}

func TestCancelLeavesTheSourceUsable(t *testing.T) {
	t.Parallel()
	stopped := make(chan struct{})
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			close(stopped)
			return
		}
		fmt.Fprint(w, "ok")
	})
	dialer := &network{}
	src := open(t, config.Source{Engine: config.Elasticsearch, DSN: server.URL}, dialer)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := ask(ctx, src.Query, nil, `{"path":"/slow"}`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("the server was not told")
	}
	if err := src.Ping(t.Context()); err != nil {
		t.Error(err)
	}
	if err := src.Close(); err != nil || !dialer.closed.Load() {
		t.Errorf("close: %v; dialer closed: %v", err, dialer.closed.Load())
	}
}

func TestConnectionsAreReused(t *testing.T) {
	t.Parallel()
	server := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
		}
		fmt.Fprint(w, "{}")
	})
	dialer := &network{}
	src := open(t, config.Source{Engine: config.Elasticsearch, DSN: server.URL}, dialer)
	for range 20 {
		if _, err := ask(t.Context(), src.Query, nil, `{"path":"/i"}`); err != nil {
			t.Fatal(err)
		}
		_, err := ask(t.Context(), src.Query, nil, `{"path":"/missing"}`)
		mentions(t, err, "404")
	}
	if got := dialer.dials.Load(); got != 1 {
		t.Errorf("40 requests took %d connections", got)
	}
}

func FuzzPathOnTheWire(f *testing.F) {
	for _, path := range []string{
		"/idx/_search", "/idx/_search/../_doc", "/idx/_search%2F..%2F_doc", "/idx/%252e%252e/_doc", `/i\_doc`, "//h/_search", "/a?b=c;d#e",
		"/collections/c/points/search/%2e%2e/payload", "/i/a%2Fb/_search", "/é /_search?q=%zz", "http://h/_search", "/%5Fsearch/.",
	} {
		f.Add(path, true)
		f.Add(path, false)
	}
	uris := make(chan string, 1)
	server := serve(f, func(_ http.ResponseWriter, r *http.Request) { uris <- r.RequestURI })
	const prefix = "/pre/fix"
	engines := map[bool]config.Engine{true: config.Qdrant, false: config.Elasticsearch}
	sources := map[bool]*Source{}
	for kind, engine := range engines {
		sources[kind] = open(f, config.Source{Engine: engine, DSN: server.URL + prefix}, &network{})
	}
	f.Fuzz(func(t *testing.T, path string, qdrant bool) {
		path = strings.ToValidUTF8(path, "%ff")
		if _, err := ask(t.Context(), sources[qdrant].Query, nil, document(t, http.MethodPost, path)); err != nil {
			select {
			case uri := <-uris:
				t.Fatalf("%q was sent as %s and failed: %v", path, uri, err)
			default:
				return
			}
		}
		uri := <-uris
		sent, isBelow := strings.CutPrefix(uri, prefix+"/")
		if !isBelow {
			t.Fatalf("%q left the prefix: %s", path, uri)
		}
		raw, _, _ := strings.Cut(sent, "?")
		var wire []string
		for encoded := range strings.SplitSeq(raw, "/") {
			segment, err := url.PathUnescape(encoded)
			if err != nil {
				t.Fatal(err)
			}
			wire = append(wire, segment)
		}
		lenient := strings.Split(strings.Join(wire, "/"), "/")
		for _, received := range [][]string{wire, lenient} {
			for _, segment := range received {
				if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, "\\\x00\r\n") {
					t.Fatalf("%q reached the server with an ambiguous segment: %s", path, uri)
				}
			}
		}
		spoken := dialects[engines[qdrant]]
		if !spoken.reads(http.MethodPost, wire) {
			t.Fatalf("%q reached the server as a write: %s", path, uri)
		}
		action, _ := searchAction(wire)
		if read, _ := searchAction(lenient); !qdrant && action != read {
			t.Fatalf("%q is read as %s or %s", path, action, read)
		}
	})
}
