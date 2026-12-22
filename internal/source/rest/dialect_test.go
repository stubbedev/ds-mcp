package rest

import (
	"errors"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func reads(t *testing.T, engine config.Engine, method, path string) bool {
	t.Helper()
	parsed, err := parseTarget(path)
	if err == nil {
		err = dialects[engine].check(parsed)
	}
	return err == nil && dialects[engine].reads(method, parsed.segments)
}

func TestReadGate(t *testing.T) {
	t.Parallel()
	search := []config.Engine{config.Elasticsearch, config.OpenSearch}
	qdrant := []config.Engine{config.Qdrant}
	for _, group := range []struct {
		name     string
		engines  []config.Engine
		reads    bool
		requests string
	}{
		{"reads of a search engine", search, true, `
			GET /
			GET /idx/_search
			GET /_cat/indices
			HEAD /idx
			GET /idx/_doc/_refresh
			POST /idx/_search
			POST /_search/scroll
			POST /idx/_count
			POST /idx/_async_search
			POST /logs/_eql/search
			POST /logs/_eql/async_search
			POST /idx/_search/template
			POST /_msearch/template
			POST /_render/template
			POST /idx/_sql
			POST /idx/_search?size=1
			POST /a,b/_msearch
			POST idx/_search/
			POST /idx/%5Fsearch
			POST /idx/type/_search
			POST /%3Clogs-%7Bnow%2Fd%7D%3E/_search`},
		{"writes of a search engine", search, false, `
			POST /idx/_doc
			POST /idx/_create
			POST /idx/_update
			POST /idx/_bulk
			POST /idx/_update_by_query
			POST /idx/_delete_by_query
			POST /_reindex
			POST /idx/_refresh
			POST /idx/_flush
			POST /idx/_forcemerge
			POST /_aliases
			POST /idx/_close
			POST /idx/_open
			POST /idx/_clone
			POST /_scripts/painless/_execute
			PUT /idx/_doc/1
			DELETE /idx/_doc/1
			DELETE /idx
			POST /my_search/_doc
			POST /scroll_data/_bulk
			POST /logs/_eql/frobnicate
			POST /_eql
			POST /idx/_frobnicate
			POST /idx
			PATCH /idx/_search
			GET /_refresh
			GET /idx/_refresh
			GET /_all/_flush
			POST /_plugins/_sql
			POST /_plugins/_ppl
			POST /idx/type/_explain
			POST /idx/type/_search/_update
			POST /idx/_doc/_search`},
		{"resolved or refused paths of a search engine", search, false, `
			POST /idx/_search/../_doc
			POST /_search/../_bulk
			POST /idx/_search/%2e%2e/_doc
			POST /idx/_search/.%2E/_doc
			POST /idx/_search/../_update_by_query
			POST /idx/_search%2F..%2F_doc
			POST /idx/_search/%252e%252e/_doc
			POST /idx/_search\..\_doc
			POST /idx/_search%5c..%5c_doc
			POST /idx%2F_doc/_search
			POST /idx//_search
			POST //idx/_search
			POST http://other/idx/_search
			POST /../_search
			POST /idx/_search;x
			POST /idx/_doc?/_search
			POST /idx/_doc#/_search
			POST /idx/_search#x
			POST /idx/_search?a=1;format=csv
			POST /idx/_search?_method=DELETE
			GET /idx?_METHOD=DELETE
			GET /idx?X-HTTP-Method-Override=DELETE
			GET /_search?source={}
			GET /_search?s%6Furce_content_type=application/json
			POST /idx/_search%00
			POST /idx/_search%0a
			POST /idx/_search%zz
			POST /idx/_search%ff`},
		{"reads of qdrant", qdrant, true, `
			GET /
			GET /collections
			GET /collections/c
			POST /collections/c/points/search
			POST /collections/c/points/scroll
			POST /collections/c/points/count
			POST /collections/c/points/query
			POST /collections/c/points
			POST /collections/c/points/query?x=1
			POST /collections/c/points/search/batch
			POST /collections/c/points/search/matrix/pairs
			POST /collections/c/facet`},
		{"writes of qdrant", qdrant, false, `
			PUT /collections/c
			PUT /collections/c/points
			POST /collections/c/points/delete
			POST /collections/c/points/payload
			POST /collections/c/points/vectors
			POST /collections/c/points/batch
			POST /collections/c/index
			DELETE /collections/c
			POST /collections/search/points/payload
			POST /collections/query/points/delete
			POST /collections/c/points/frobnicate
			POST /collections/c/points/query/delete
			POST /collections/c/shards/search/snapshots/upload
			POST /collections/c/points/search/../payload
			POST /collections/c/points/count/../../c/points/delete
			POST /collections/c/points/query/%2e%2e/payload
			POST /collections/c%2Fpoints%2Fdelete/points/search
			POST /points/search`},
	} {
		for _, engine := range group.engines {
			for line := range strings.SplitSeq(strings.TrimSpace(group.requests), "\n") {
				method, path, _ := strings.Cut(strings.TrimSpace(line), " ")
				if got := reads(t, engine, method, path); got != group.reads {
					t.Errorf("%s: %s %s is a read: %v, want %v", group.name, method, path, got, group.reads)
				}
			}
		}
	}
	for _, control := range []string{"/idx/_se\narch", "/idx/_search\t", "/idx/_search?a=\r\n"} {
		if _, err := parseTarget(control); !errors.Is(err, errControl) {
			t.Errorf("%q: %v", control, err)
		}
	}
}

func TestContainers(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		engine config.Engine
		path   string
		want   string
	}{
		{config.Elasticsearch, "/people/_search", "people"},
		{config.Elasticsearch, "a,b%2Cc/_search?x=1", "a b c"},
		{config.Elasticsearch, "/x/../people", "people"},
		{config.Elasticsearch, "/_search", ""},
		{config.Elasticsearch, "/", ""},
		{config.Elasticsearch, "/collections/_search", "collections"},
		{config.Qdrant, "/collections/people/points/search", "people"},
		{config.Qdrant, "/collections", ""},
		{config.Qdrant, "/telemetry", ""},
	} {
		parsed, err := parseTarget(test.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(dialects[test.engine].containers(parsed.segments), " "); got != test.want {
			t.Errorf("%s %s: %q, want %q", test.engine, test.path, got, test.want)
		}
	}
}
