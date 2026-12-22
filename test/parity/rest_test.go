//go:build parity

package parity

import (
	"fmt"
	"maps"
	"net/http"
	"testing"
)

const (
	issueRestDSN = 38

	restNoteWithPII = `{"id":2,"note":"` + noteWithPII + `"}`
)

func rest(method, path string, body any) any {
	request := object{"method": method, "path": path}
	if body != nil {
		request["body"] = body
	}
	text, err := encode(request)
	if err != nil {
		panic(err)
	}
	return raw(string(text))
}

func searchImage(name, heapVariable string, features map[string]string) image {
	env := map[string]string{
		heapVariable: "-Xms512m -Xmx512m", "discovery.type": "single-node", "cluster.routing.allocation.disk.threshold_enabled": "false",
	}
	maps.Copy(env, features)
	return image{
		name: name, port: portSearch, memory: 1536 * megabyte, env: env,
		ready: healthy("/_cluster/health?wait_for_status=green&timeout=1s", portSearch),
	}
}

func TestElasticsearch(t *testing.T) {
	t.Parallel()
	t.Run("stub", func(t *testing.T) { testRestStub(t, engineElasticsearch, headerAuthorization, "ApiKey k3y") })
	c := startContainer(t, searchImage(imageElasticsearch, "ES_JAVA_OPTS", map[string]string{
		"xpack.security.enabled": "false", "xpack.ml.enabled": "false", "ingest.geoip.downloader.enabled": "false",
	}))
	s := testSearch(t, engineElasticsearch, c)
	runChecks(t, s.conceals("pii in _sql rows", toolQuery,
		onSource(sourceRedact, rest(http.MethodPost, "/_sql?format=json", object{"query": "SELECT id, password FROM people WHERE id = 1"})), "hunter2").forIssue(issueErrorPII))
}

func TestOpenSearch(t *testing.T) {
	t.Parallel()
	t.Run("stub", func(t *testing.T) { testRestStub(t, engineOpenSearch, headerAuthorization, "ApiKey k3y") })
	c := startContainer(t, searchImage(imageOpenSearch, "OPENSEARCH_JAVA_OPTS", map[string]string{
		"DISABLE_SECURITY_PLUGIN": "true", "DISABLE_INSTALL_DEMO_CONFIG": "true", "DISABLE_PERFORMANCE_ANALYZER_AGENT_CLI": "true",
	}))
	testSearch(t, engineOpenSearch, c)
}

func testSearch(t *testing.T, kind string, c runningContainer) *session {
	t.Helper()
	hits := func(first, second string) string {
		return `{"hits":{"hits":[{"_source":` + first + `},{"_source":` + second + `}]}}`
	}
	const found = "/people/_search?filter_path=hits.hits._source&_source_includes=id,email,note&sort=id&q=id:%3C3"
	e := engine{
		kind:       kind,
		connection: object{"host": c.host, "port": c.port},
		container:  c.GetContainerID(),
		setup: []any{
			rest(http.MethodPut, "/people", object{
				"settings": object{"number_of_replicas": 0, "number_of_shards": 1},
				"mappings": object{"properties": object{
					"id": object{"type": "integer"}, "email": object{"type": "keyword"}, "note": object{"type": "text"}, "password": object{"type": "keyword"},
				}},
			}),
			rest(http.MethodPut, "/people/_doc/1?refresh=true", object{"id": 1, "email": "a@b.co", "note": "hi", "password": "hunter2"}),
			rest(http.MethodPut, "/people/_doc/2?refresh=true", object{"id": 2, "note": noteWithPII}),
		},
		contents:    `{"engine":"` + kind + `","indices":[{"index":"people","health":"green","status":"open","docs.count":"2","store.size":"$any"}]}`,
		table:       "people",
		description: `{"engine":"` + kind + `","index":"people","detail":{"people":{"mappings":{"properties":{"id":{"type":"integer"},"email":{"type":"keyword"},"note":{"type":"text"},"password":{"type":"keyword"}}}}}}`,
		read:        exchange{payload: rest(http.MethodGet, found, nil), want: hits(`{"id":1,"email":"a@b.co","note":"hi"}`, restNoteWithPII)},
		reads: []exchange{
			{name: "without a method", payload: raw(`{"path":"/people/_count?filter_path=count"}`), want: `{"count":2}`},
			{name: "without a leading slash", payload: raw(`{"path":"people/_count?filter_path=count"}`), want: `{"count":2}`},
			{name: "with a POST body", payload: rest(http.MethodPost, "/people/_count?filter_path=count", object{"query": object{"term": object{"id": 1}}}), want: `{"count":1}`},
			{name: "of a text endpoint", payload: rest(http.MethodGet, "/_cat/indices?h=index", nil), want: `"people\n"`, issue: issueRestDSN},
		},
		write:       rest(http.MethodPost, "/people/_doc/9?refresh=true&filter_path=result,_id", object{"id": 9, "note": "fresh"}),
		writeResult: `{"_id":"9","result":"created"}`,
		written:     rest(http.MethodGet, "/people/_count?q=note:fresh&filter_path=count", nil),
		before:      `{"count":0}`,
		after:       `{"count":1}`,
		sensitive:   rest(http.MethodGet, found, nil),
		redacted:    hits(`{"id":1,"email":"[redacted]","note":"hi"}`, `{"id":2,"note":"call [redacted] or [redacted]"}`),
		hashed:      hits(`{"id":1,"email":"`+hashedEmail+`","note":"hi"}`, `{"id":2,"note":"call `+hashedPhone+` or `+hashedOther+`"}`),
		absent:      hits(`{"id":1,"note":"hi"}`, `{"id":2,"note":"call [redacted] or [redacted]"}`),
	}
	s := e.run(t)
	runChecks(
		t,
		s.refuses("query of a missing index", toolQuery, onSource(sourceWritable, rest(http.MethodGet, "/missing/_search", nil)), "404", "index_not_found_exception"),
		s.refuses("schema of a missing index", toolSchema, object{"source": sourceWritable, "table": "missing"}, "index_not_found_exception"),
	)
	return s
}

func TestQdrant(t *testing.T) {
	t.Parallel()
	t.Run("stub", func(t *testing.T) { testRestStub(t, engineQdrant, headerAPIKey, "k3y") })
	const apiKey = "s3cret/key"
	c := startContainer(t, image{
		name: imageQdrant, port: portQdrant, memory: 512 * megabyte,
		env:   map[string]string{"QDRANT__SERVICE__API_KEY": apiKey},
		ready: healthy("/readyz", portQdrant),
	})
	points := func(items string) string {
		return `{"result":{"points":[` + items + `],"next_page_offset":null},"status":"ok","time":"$any"}`
	}
	point := func(id int, payload string) string { return fmt.Sprintf(`{"id":%d,"payload":%s}`, id, payload) }
	scroll := rest(http.MethodPost, "/collections/people/points/scroll", object{"filter": object{"must": []any{object{"has_id": []int{1, 2}}}}})
	count := func(n int) string { return fmt.Sprintf(`{"result":{"count":%d},"status":"ok","time":"$any"}`, n) }
	const updated = `{"result":{"operation_id":"$any","status":"completed"},"status":"ok","time":"$any"}`
	e := engine{
		kind:       engineQdrant,
		connection: object{"host": c.host, "port": c.port, "api_key": apiKey},
		container:  c.GetContainerID(),
		setup: []any{
			rest(http.MethodPut, "/collections/people", object{"vectors": object{"size": 2, "distance": "Dot"}}),
			rest(http.MethodPut, "/collections/people/points?wait=true", object{"points": []any{
				object{"id": 1, "vector": []int{1, 0}, "payload": object{"email": "a@b.co", "note": "hi"}},
				object{"id": 2, "vector": []int{0, 1}, "payload": object{"note": noteWithPII}},
			}}),
		},
		contents:    `{"engine":"qdrant","collections":{"result":{"collections":[{"name":"people"}]},"status":"ok","time":"$any"}}`,
		table:       "people",
		description: `{"engine":"qdrant","collection":"people","detail":"$any"}`,
		read:        exchange{payload: scroll, want: points(point(1, `{"email":"a@b.co","note":"hi"}`) + "," + point(2, `{"note":"`+noteWithPII+`"}`))},
		reads: []exchange{
			{name: "of the nearest points", payload: rest(http.MethodPost, "/collections/people/points/search", object{"vector": []int{1, 0}, "limit": 1}), want: `{"result":[{"id":1,"version":"$any","score":1}],"status":"ok","time":"$any"}`},
			{name: "of points by id", payload: rest(http.MethodPost, "/collections/people/points", object{"ids": []int{1}, "with_payload": false}), want: `{"result":[{"id":1}],"status":"ok","time":"$any"}`},
		},
		write:       rest(http.MethodPut, "/collections/people/points?wait=true", object{"points": []any{object{"id": 9, "vector": []int{1, 1}}}}),
		writeResult: updated,
		written:     rest(http.MethodPost, "/collections/people/points/count", object{"exact": true, "filter": object{"must": []any{object{"has_id": []int{9}}}}}),
		before:      count(0),
		after:       count(1),
		sensitive:   scroll,
		redacted:    points(point(1, `{"email":"[redacted]","note":"hi"}`) + "," + point(2, `{"note":"call [redacted] or [redacted]"}`)),
		hashed:      points(point(1, `{"email":"`+hashedEmail+`","note":"hi"}`) + "," + point(2, `{"note":"call `+hashedPhone+` or `+hashedOther+`"}`)),
		absent:      points(point(1, `{"note":"hi"}`) + "," + point(2, `{"note":"call [redacted] or [redacted]"}`)),
	}
	s := e.run(t)
	runChecks(t, s.refuses("query of a missing collection", toolQuery, onSource(sourceWritable, rest(http.MethodGet, "/collections/missing", nil)), "404", "missing"))
}

func testRestStub(t *testing.T, kind, keyHeader, keyValue string) {
	t.Helper()
	server := startStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/text":
			answering("text/plain; charset=UTF-8", "epoch green\n")(w, r)
		case "/list":
			answering(contentJSON, "[1,2]")(w, r)
		case "/broken":
			w.Header().Set(headerContentType, contentText)
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, "upstream is asleep")
		case "/_sql":
			answering(contentJSON, `{"columns":[{"name":"id","type":"integer"},{"name":"password","type":"keyword"}],"rows":[[1,"hunter2"]]}`)(w, r)
		default:
			answering(contentJSON, `{"ok":true}`)(w, r)
		}
	})
	s := startConfigured(t, sources(object{
		"key":    object{"engine": kind, "uri": server.URL, "api_key": "k3y"},
		"login":  object{"engine": kind, "dsn": server.URL, "user": "u", "password": "p@ss:w/rd"},
		"dsn":    object{"engine": kind, "dsn": "http://u:pw@" + server.host() + "/prefix"},
		"plain":  object{"engine": kind, "dsn": server.URL},
		"redact": object{"engine": kind, "dsn": server.URL, "pii": true},
	}))
	sees := func(name, source string, inspect func(seenRequest) error) check {
		return check{name: name, run: func() error {
			if err := s.expect(toolQuery, onSource(source, rest(http.MethodGet, "/i/_search?size=1", nil)), `{"ok":true}`); err != nil {
				return err
			}
			request, err := server.last()
			if err != nil {
				return err
			}
			return inspect(request)
		}}
	}
	authorized := func(user, password string) func(seenRequest) error {
		return func(seen seenRequest) error {
			if got, want := seen.header.Get(headerAuthorization), basicAuth(user, password); got != want {
				return mismatchf("Authorization is %q, want %q", got, want)
			}
			return nil
		}
	}
	runChecks(
		t,
		sees("the API key header", "key", func(seen seenRequest) error {
			if got := seen.header.Get(keyHeader); got != keyValue {
				return mismatchf("%s is %q, want %q", keyHeader, got, keyValue)
			}
			return nil
		}),
		sees("the path and query string", "plain", func(seen seenRequest) error {
			if seen.path != "/i/_search" || seen.query != "size=1" {
				return mismatchf("the server saw %s?%s", seen.path, seen.query)
			}
			return nil
		}),
		sees("the user and password fields", "login", authorized("u", "p@ss:w/rd")),
		sees("the login of the DSN", "dsn", authorized("u", "pw")).forIssue(issueRestDSN),
		sees("the path of the DSN", "dsn", func(seen seenRequest) error {
			if seen.path != "/prefix/i/_search" {
				return mismatchf("the server saw the path %s", seen.path)
			}
			return nil
		}).forIssue(issueRestDSN),
		s.expects("a text body", toolQuery, onSource("plain", rest(http.MethodGet, "/text", nil)), `"epoch green\n"`).forIssue(issueRestDSN),
		s.expects("a body that is not an object", toolQuery, onSource("plain", rest(http.MethodGet, "/list", nil)), "[1,2]"),
		s.refuses("an error status", toolQuery, onSource("plain", rest(http.MethodGet, "/broken", nil)), "502"),
		s.refuses("a text error body", toolQuery, onSource("plain", rest(http.MethodGet, "/broken", nil)), "upstream is asleep").forIssue(issueRestDSN),
		s.refuses("a request without a path", toolQuery, onSource("plain", raw(`{"method":"GET"}`)), "path"),
		s.refuses("a method that is not text", toolQuery, onSource("plain", raw(`{"method":1,"path":"/"}`)), "method"),
	)
	if kind != engineQdrant {
		runChecks(t, s.conceals("pii named by column objects", toolQuery, onSource("redact", rest(http.MethodPost, "/_sql", object{"query": "SELECT 1"})), "hunter2").forIssue(issueErrorPII))
	}
}

func basicAuth(user, password string) string {
	request := http.Request{Header: http.Header{}}
	request.SetBasicAuth(user, password)
	return request.Header.Get(headerAuthorization)
}
