//go:build integration

package rest

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

func start(t *testing.T, engine config.Engine, image, port, ready string, memory int64, env map[string]string) *Source {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	c, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts(port),
		testcontainers.WithEnv(env),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Memory = memory
			host.MemorySwap = memory
		}),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForHTTP(ready).WithPort(port)),
	)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	mapped, err := c.MappedPort(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	return open(t, config.Source{Engine: engine}, &network{reroute: net.JoinHostPort("127.0.0.1", strconv.Itoa(int(mapped.Num())))})
}

type step struct {
	name, query string
	want        []string
	refused     string
}

func follow(t *testing.T, run run, redactor result.Redactor, steps []step) {
	t.Helper()
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			got, err := ask(t.Context(), run, redactor, s.query)
			if redactor != nil && strings.Contains(got, "hunter2") {
				t.Errorf("leaked: %s", got)
			}
			if s.refused != "" {
				mentions(t, err, s.refused)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range s.want {
				if !strings.Contains(got, text) {
					t.Errorf("%s does not contain %s", got, text)
				}
			}
		})
	}
}

func TestElasticsearch(t *testing.T) {
	src := start(t, config.Elasticsearch, "elasticsearch:8.19.0", "9200/tcp", "/_cluster/health?wait_for_status=yellow&timeout=1s", 1536<<20, map[string]string{
		"ES_JAVA_OPTS": "-Xms512m -Xmx512m", "discovery.type": "single-node", "xpack.security.enabled": "false", "xpack.ml.enabled": "false",
		"ingest.geoip.downloader.enabled": "false", "cluster.routing.allocation.disk.threshold_enabled": "false",
	})
	follow(t, src.Execute, nil, []step{
		{name: "bulk lines", query: `{"method":"POST","path":"/_bulk?refresh=true","body":"{\"index\":{\"_index\":\"people\",\"_id\":\"a/b c\"}}\n{\"id\":1,\"password\":\"hunter2\"}\n{\"index\":{\"_index\":\"people\",\"_id\":\"2\"}}\n{\"id\":2,\"password\":\"hunter2\"}"}`, want: []string{`"errors":false`}},
		{name: "date math index", query: `{"method":"PUT","path":"/%3Clogs-%7Bnow%2Fd%7D%3E","body":{}}`, want: []string{`"acknowledged":true`, `"index":"logs-2`}},
	})
	follow(t, src.Query, nil, []step{
		{name: "document id with a slash", query: `{"path":"/people/_doc/a%2Fb%20c"}`, want: []string{`"_id":"a/b c"`}},
		{name: "multi search lines", query: `{"method":"POST","path":"/people/_msearch","body":"{}\n{\"size\":1}\n{}\n{\"size\":0}"}`, want: []string{`"responses":[{`, `"hunter2"`}},
		{name: "wildcards and lists", query: `{"path":"/peop*,logs-*/_count?ignore_unavailable=true&pretty"}`, want: []string{`"count":2`}},
		{name: "text", query: `{"path":"/_cat/indices/people?h=index&v"}`, want: []string{`"index\npeople\n"`}},
		{name: "refresh by GET", query: `{"path":"/people/_refresh"}`, refused: "not a read"},
	})
	const sql = `"query":"SELECT id, password FROM people ORDER BY id"`
	follow(t, src.Execute, rules("password"), []step{
		{name: "redacted search", query: `{"path":"/people/_search"}`, want: []string{`"password":"[redacted]"`}},
		{name: "redacted sql", query: `{"method":"POST","path":"/_sql","body":{` + sql + `}}`, want: []string{`"rows":[[1,"[redacted]"],[2,"[redacted]"]]`}},
		{name: "redacted sql page", query: `{"method":"POST","path":"/_sql","body":{"fetch_size":1,` + sql + `}}`, want: []string{`"cursor"`, `[[1,"[redacted]"]]`}},
		{name: "columnar", query: `{"method":"POST","path":"/_sql","body":{"columnar":true,` + sql + `}}`, refused: "columnar"},
		{name: "columnar as text", query: `{"method":"POST","path":"/_sql","body":{"columnar":"true",` + sql + `}}`, refused: "columnar"},
		{name: "rows only", query: `{"method":"POST","path":"/_sql?filter_path=rows","body":{` + sql + `}}`, refused: "filter_path"},
		{name: "nameless columns", query: `{"method":"POST","path":"/_sql?filter_path=rows,columns.type","body":{` + sql + `}}`, refused: "filter_path"},
		{name: "esql", query: `{"method":"POST","path":"/_query","body":{"query":"FROM people | KEEP password"}}`, refused: "columnar"},
		{name: "csv", query: `{"method":"POST","path":"/_sql?format=csv","body":{` + sql + `}}`, refused: "format=csv"},
		{name: "cat is json", query: `{"path":"/_cat/indices/people?h=index"}`, want: []string{`[{"index":"people"}]`}},
	})
	paged, err := ask(t.Context(), src.Execute, nil, `{"method":"POST","path":"/_sql?filter_path=cursor","body":{"fetch_size":1,`+sql+`}}`)
	if err != nil {
		t.Fatal(err)
	}
	follow(t, src.Query, rules("password"), []step{{name: "cursor page", query: `{"method":"POST","path":"/_sql","body":` + paged + `}`, refused: "fetch_size"}})
}

func TestQdrant(t *testing.T) {
	src := start(t, config.Qdrant, "qdrant/qdrant:v1.20.2", "6333/tcp", "/readyz", 512<<20, nil)
	follow(t, src.Execute, nil, []step{
		{name: "create", query: `{"method":"PUT","path":"/collections/my%20people","body":{"vectors":{"size":2,"distance":"Dot"}}}`, want: []string{`"result":true`}},
		{name: "index", query: `{"method":"PUT","path":"/collections/my people/index?wait=true","body":{"field_name":"name","field_schema":"keyword"}}`, want: []string{`"completed"`}},
		{name: "upsert", query: `{"method":"PUT","path":"/collections/my people/points?wait=true","body":{"points":[{"id":1,"vector":[1,0],"payload":{"name":"x","password":"hunter2"}}]}}`, want: []string{`"completed"`}},
	})
	const path = `{"method":"POST","path":"/collections/my people/`
	follow(t, src.Query, rules("password"), []step{
		{name: "scroll", query: path + `points/scroll","body":{}}`, want: []string{`"password":"[redacted]"`}},
		{name: "query groups", query: path + `points/query/groups","body":{"query":[1,0],"group_by":"name","with_payload":true}}`, want: []string{`"password":"[redacted]"`}},
		{name: "matrix", query: path + `points/search/matrix/pairs","body":{"sample":2,"limit":1}}`, want: []string{`"pairs"`}},
		{name: "facet", query: path + `facet","body":{"key":"name"}}`, want: []string{`"count":1`}},
		{name: "text", query: `{"path":"/metrics"}`, want: []string{"collections_total"}},
		{name: "delete", query: path + `points/delete","body":{"points":[1]}}`, refused: "not a read"},
	})
	got, err := finished(nil, func(out *result.Encoder) error { return src.Schema(t.Context(), "", "my people", out) })
	if err != nil || !strings.Contains(got, `"points_count":1`) {
		t.Errorf("schema: %s, %v", got, err)
	}
}
