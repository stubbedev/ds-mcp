//go:build integration

package mongo

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	image        = "mongo:8"
	mongoPort    = "27017/tcp"
	memory       = 768 << 20
	rootUser     = "root"
	rootPassword = "simple"
	testDatabase = "app"
	manyRows     = 300
	defaultLimit = 1000
)

type server struct {
	*testcontainers.DockerContainer
}

func startServer(t *testing.T) server {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	c, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts(mongoPort),
		testcontainers.WithEnv(map[string]string{"MONGO_INITDB_ROOT_USERNAME": rootUser, "MONGO_INITDB_ROOT_PASSWORD": rootPassword}),
		testcontainers.WithCmd("--wiredTigerCacheSizeGB", "0.25"),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) {
			host.Memory = memory
			host.MemorySwap = memory
		}),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForLog("Waiting for connections").WithOccurrence(2)),
	)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	return server{c}
}

// DialContext ignores the address: docker publishes another port after a restart.
func (s server) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	port, err := s.MappedPort(ctx, mongoPort)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port.Num()))))
}

func (server) Close() error { return nil }

func open(t *testing.T, cfg config.Source, dialer dial.Dialer) *Source {
	t.Helper()
	cfg.Engine = config.MongoDB
	src, err := New(cfg, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := src.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return src
}

type run func(context.Context, source.Request, *result.Encoder) error

func ask(ctx context.Context, run run, query string, limit int) (string, error) {
	return finished(func(out *result.Encoder) error {
		return run(ctx, source.Request{Query: jsontext.Value(query), Limit: limit}, out)
	})
}

func finished(write func(*result.Encoder) error) (string, error) {
	out := result.New(nil)
	defer out.Release()
	if err := write(out); err != nil {
		return "", err
	}
	value, err := out.Finish(result.NewStore())
	return string(value), err
}

func must(t *testing.T, run run, query string) string {
	t.Helper()
	got, err := ask(t.Context(), run, query, defaultLimit)
	if err != nil {
		t.Fatalf("%.200s: %v", query, err)
	}
	return got
}

type table struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated"`
}

func (s *Source) openCursors(t *testing.T) int {
	t.Helper()
	var status struct {
		Metrics struct {
			Cursor struct {
				Open struct {
					Total int `json:"total"`
				} `json:"open"`
			} `json:"cursor"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal([]byte(must(t, s.Query, `{"serverStatus":1}`)), &status); err != nil {
		t.Fatal(err)
	}
	return status.Metrics.Cursor.Open.Total
}

func (s *Source) expectNoOpenCursors(t *testing.T) {
	t.Helper()
	var open int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if open = s.openCursors(t); open == 0 {
			return
		}
	}
	t.Errorf("%d cursors are still open on the server", open)
}

func TestMongoDB(t *testing.T) {
	t.Parallel()
	db := startServer(t)
	src := open(t, config.Source{Host: "db.internal", User: rootUser, Password: rootPassword, DefaultDatabase: testDatabase}, db)
	if err := src.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := make([]string, manyRows)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"_id":%d,"text":"row %d"}`, i, i)
	}
	must(t, src.Execute, `{"insert":"many","documents":[`+strings.Join(rows, ",")+`]}`)

	t.Run("limits", func(t *testing.T) { testLimits(t, src) })
	t.Run("commands", func(t *testing.T) { testCommands(t, src) })
	t.Run("schema", func(t *testing.T) { testSchema(t, src) })
	t.Run("tailable cursor", func(t *testing.T) { testTailable(t, src) })
	t.Run("cancellation", func(t *testing.T) { testCancellation(t, src) })
	t.Run("credentials", func(t *testing.T) { testCredentials(t, src, db) })
	t.Run("open cursors are counted", func(t *testing.T) { testOpenCursorsAreCounted(t, src) })
	t.Run("restart", func(t *testing.T) { testRestart(t, src, db) })
}

func testLimits(t *testing.T, src *Source) {
	tests := []struct {
		query     string
		limit     int
		rows      int
		truncated bool
	}{
		{`{"find":"many"}`, defaultLimit, manyRows, false},
		{`{"aggregate":"many","pipeline":[]}`, defaultLimit, manyRows, false},
		{`{"find":"many"}`, manyRows, manyRows, false},
		{`{"find":"many"}`, manyRows - 1, manyRows - 1, true},
		{`{"find":"many"}`, 200, 200, true},
		{`{"find":"many"}`, 101, 101, true},
		{`{"find":"many"}`, 50, 50, true},
		{`{"aggregate":"many","pipeline":[]}`, 200, 200, true},
		{`{"find":"many","limit":5}`, defaultLimit, 5, false},
		{`{"find":"many","limit":5}`, 5, 5, false},
		{`{"find":"many","limit":6}`, 5, 5, true},
		{`{"find":"many","limit":250}`, defaultLimit, 250, false},
		{`{"find":"many","limit":0}`, defaultLimit, manyRows, false},
		{`{"find":"many","limit":-5}`, defaultLimit, 5, false},
		{`{"find":"many","limit":-50}`, 20, 20, true},
		{`{"find":"many","limit":5.0}`, defaultLimit, 5, false},
		{`{"find":"many","limit":{"$numberDecimal":"5"}}`, defaultLimit, 5, false},
		{`{"find":"many","limit":{"$numberDecimal":"500"}}`, 20, 20, true},
		{`{"aggregate":"many","pipeline":[{"$limit":5}]}`, defaultLimit, 5, false},
		{`{"find":"many","batchSize":7}`, defaultLimit, manyRows, false},
		{`{"find":"many","batchSize":0}`, 20, 20, true},
		{`{"find":"many","batchSize":7}`, 20, 20, true},
		{`{"aggregate":"many","pipeline":[],"cursor":{"batchSize":7}}`, 20, 20, true},
		{`{"find":"many","batchSize":500}`, defaultLimit, manyRows, false},
		{`{"find":"many","maxTimeMS":5000}`, defaultLimit, manyRows, false},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%s up to %d", tc.query, tc.limit), func(t *testing.T) {
			for name, run := range map[string]run{"query": src.Query, "execute": src.Execute} {
				text, err := ask(t.Context(), run, tc.query, tc.limit)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				var got table
				if err := json.Unmarshal([]byte(text), &got); err != nil {
					t.Fatal(err)
				}
				if len(got.Rows) != tc.rows || got.RowCount != tc.rows || got.Truncated != tc.truncated {
					t.Errorf("%s: %d rows, row_count %d, truncated %v; want %d, %v", name, len(got.Rows), got.RowCount, got.Truncated, tc.rows, tc.truncated)
				}
				for i, row := range got.Rows {
					if row[0] != float64(i) || row[1] != fmt.Sprintf("row %d", i) {
						t.Fatalf("%s: row %d is %v", name, i, row)
					}
				}
			}
			src.expectNoOpenCursors(t)
		})
	}
}

func testCommands(t *testing.T, src *Source) {
	const everyType = `{"_id":{"$oid":"507f1f77bcf86cd799439011"},"int":1,"long":9223372036854775807,"double":1.5,` +
		`"nan":{"$numberDouble":"NaN"},"decimal":{"$numberDecimal":"12.50"},"bool":true,"null":null,"text":"blåbær",` +
		`"array":[1,"x"],"object":{"b":1,"a":2},"date":{"$date":"2026-01-02T03:04:05.12Z"},"old":{"$date":{"$numberLong":"-1000"}},` +
		`"binary":{"$binary":{"base64":"/wA=","subType":"00"}},"regex":{"$regularExpression":{"pattern":"^a","options":"i"}},` +
		`"timestamp":{"$timestamp":{"t":1,"i":2}},"min":{"$minKey":1},"max":{"$maxKey":1},"code":{"$code":"f"},` +
		`"scoped":{"$code":"f","$scope":{"x":1}},"symbol":{"$symbol":"s"},"undefined":{"$undefined":true},` +
		`"pointer":{"$dbPointer":{"$ref":"a.b","$id":{"$oid":"507f1f77bcf86cd799439011"}}}}`
	steps := []struct {
		run         run
		query, want string
	}{
		{src.Execute, `{"insert":"types","documents":[` + everyType + `]}`, `{"n":1,"ok":1.0}`},
		{src.Query, `{"find":"types","projection":{"_id":0,"long":1,"nan":1}}`, `{"columns":["long","nan"],"rows":[[9223372036854775807,{"$numberDouble":"NaN"}]],"row_count":1,"truncated":false}`},
		{src.Execute, `{"insert":"types","documents":[{"_id":"mixed"}]}`, `{"n":1,"ok":1.0}`},
		{src.Query, `{"find":"types","sort":{"int":-1}}`, `{"documents":[` + everyType + `,{"_id":"mixed"}],"count":2,"has_more":false}`},
		{src.Query, `{"count":"many"}`, `{"n":300,"ok":1.0}`},
		{src.Query, `{"distinct":"many","key":"_id","query":{"_id":{"$lt":2}}}`, `{"values":[0,1],"ok":1.0}`},
		{src.Query, `{"find":"many","filter":{"text":{"$regex":"^ROW 299$","$options":"i"}}}`, `{"columns":["_id","text"],"rows":[[299,"row 299"]],"row_count":1,"truncated":false}`},
		{src.Query, `{"find":"many","filter":{"_id":-1}}`, `{"documents":[],"count":0,"has_more":false}`},
		{src.Execute, `{"aggregate":"many","pipeline":[{"$match":{"_id":{"$lt":3}}},{"$out":"copy"}]}`, `{"documents":[],"count":0,"has_more":false}`},
		{src.Query, `{"count":"copy"}`, `{"n":3,"ok":1.0}`},
		{src.Execute, `{"delete":"copy","deletes":[{"q":{},"limit":0}]}`, `{"n":3,"ok":1.0}`},
	}
	for _, step := range steps {
		if got := must(t, step.run, step.query); got != step.want {
			t.Errorf("%.100s\ngot  %s\nwant %s", step.query, got, step.want)
		}
	}
	if got := must(t, src.Execute, `{"insert":"copy","ordered":false,"documents":[{"_id":1},{"_id":1},{"_id":2}]}`); !strings.HasPrefix(got, `{"n":2,"writeErrors":[{"index":1,"code":11000,`) {
		t.Errorf("partly failed insert: %s", got)
	}
	for _, query := range []string{
		`{"explain":{"find":"many"},"verbosity":"queryPlanner"}`,
		`{"aggregate":"many","pipeline":[],"explain":true}`,
	} {
		if got := must(t, src.Query, query); !strings.Contains(got, `"queryPlanner"`) {
			t.Errorf("%s: %s", query, got)
		}
	}
	if _, err := ask(t.Context(), src.Query, `{"find":"many","filter":{"$nope":1}}`, defaultLimit); err == nil || !strings.Contains(err.Error(), "$nope") {
		t.Errorf("invalid operator: %v", err)
	}
	src.expectNoOpenCursors(t)
}

func testSchema(t *testing.T, src *Source) {
	must(t, src.Execute, `{"createIndexes":"many","indexes":[{"key":{"text":1,"_id":-1},"name":"by_text","unique":true}]}`)
	tests := []struct{ database, table, want string }{
		{"", "", `{"engine":"mongodb","collections":["copy","many","types"]}`},
		{"other", "", `{"engine":"mongodb","collections":[]}`},
		{"", "many", `{"engine":"mongodb","collection":"many","indexes":[{"v":2,"key":{"_id":1},"name":"_id_"},{"v":2,"key":{"text":1,"_id":-1},"name":"by_text","unique":true}]}`},
	}
	for _, tc := range tests {
		got, err := finished(func(out *result.Encoder) error { return src.Schema(t.Context(), tc.database, tc.table, out) })
		if err != nil || got != tc.want {
			t.Errorf("schema of %q %q\ngot  %s, %v\nwant %s", tc.database, tc.table, got, err, tc.want)
		}
	}
	_, err := finished(func(out *result.Encoder) error { return src.Schema(t.Context(), "", "nowhere", out) })
	if err == nil || !strings.Contains(err.Error(), "NamespaceNotFound") {
		t.Errorf("schema of a missing collection: %v", err)
	}
}

func testOpenCursorsAreCounted(t *testing.T, src *Source) {
	must(t, src.Execute, `{"listCollections":1,"cursor":{"batchSize":0}}`)
	if open := src.openCursors(t); open != 1 {
		t.Errorf("%d open cursors after leaving one open", open)
	}
}

func testTailable(t *testing.T, src *Source) {
	must(t, src.Execute, `{"create":"log","capped":true,"size":4096}`)
	must(t, src.Execute, `{"insert":"log","documents":[{"_id":1},{"_id":2}]}`)
	const want = `{"columns":["_id"],"rows":[[1],[2]],"row_count":2,"truncated":false}`
	if got := must(t, src.Query, `{"find":"log","tailable":true}`); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	src.expectNoOpenCursors(t)
}

func testCancellation(t *testing.T, src *Source) {
	const slow = `{"find":"many","batchSize":2,"filter":{"$where":"sleep(50) || true"}}`
	for name, wait := range map[string]time.Duration{"during the first batch": 60 * time.Millisecond, "between batches": time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), wait)
		started := time.Now()
		_, err := ask(ctx, src.Query, slow, defaultLimit)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > wait+2*time.Second {
			t.Errorf("%s: error = %v after %v", name, err, time.Since(started))
		}
		src.expectNoOpenCursors(t)
	}
	running := must(t, func(ctx context.Context, req source.Request, out *result.Encoder) error {
		req.Database = adminDatabase
		return src.Query(ctx, req, out)
	}, `{"aggregate":1,"pipeline":[{"$currentOp":{}},{"$match":{"command.find":"many"}}]}`)
	if running != `{"documents":[],"count":0,"has_more":false}` {
		t.Errorf("still running on the server: %s", running)
	}
}

func testCredentials(t *testing.T, src *Source, db server) {
	const user = `us@r:/%?`
	for _, database := range []string{adminDatabase, testDatabase} {
		create, err := json.Marshal(struct {
			CreateUser string   `json:"createUser"`
			Password   string   `json:"pwd"`
			Roles      []object `json:"roles"`
		}{user, awkwardPassword, []object{{"role": "read", "db": testDatabase}}})
		if err != nil {
			t.Fatal(err)
		}
		must(t, func(ctx context.Context, req source.Request, out *result.Encoder) error {
			req.Database = database
			return src.Execute(ctx, req, out)
		}, string(create))
	}
	for name, cfg := range map[string]config.Source{
		"stored in admin":        {DefaultDatabase: testDatabase, User: user, Password: awkwardPassword},
		"stored in the database": {Database: testDatabase, User: user, Password: awkwardPassword},
		"dsn":                    {DSN: "mongodb://" + rootUser + ":" + rootPassword + "@db.internal/" + testDatabase + "?authSource=admin"},
	} {
		if got := must(t, open(t, cfg, db).Query, `{"count":"many"}`); got != `{"n":300,"ok":1.0}` {
			t.Errorf("%s: %s", name, got)
		}
	}
	_, err := ask(t.Context(), open(t, config.Source{Database: testDatabase, User: user, Password: "wrong-secret"}, db).Query, `{"count":"many"}`, 1)
	if err == nil || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("wrong password: %v", err)
	}
}

type object = map[string]string

func testRestart(t *testing.T, src *Source, db server) {
	stop := 10 * time.Second
	if err := db.Stop(t.Context(), &stop); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := ask(ctx, src.Query, `{"count":"many"}`, 1); err == nil {
		t.Error("a stopped server answered")
	}
	if err := db.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := must(t, src.Query, `{"count":"many"}`); got != `{"n":300,"ok":1.0}` {
		t.Errorf("after the restart: %s", got)
	}
}
