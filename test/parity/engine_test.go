//go:build parity

package parity

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"testing"
)

const (
	engineMySQL         = "mysql"
	engineMariaDB       = "mariadb"
	enginePostgres      = "postgres"
	engineMSSQL         = "mssql"
	engineClickHouse    = "clickhouse"
	engineMongoDB       = "mongodb"
	engineRedis         = "redis"
	engineValkey        = "valkey"
	engineElasticsearch = "elasticsearch"
	engineOpenSearch    = "opensearch"
	engineQdrant        = "qdrant"
	engineSQLite        = "sqlite"
)

const (
	sourceWritable = "writable"
	sourceReadonly = "readonly"
	sourceRedact   = "redact"
	sourceHash     = "hash"
	sourceDrop     = "drop"
	sourceDocker   = "docker"

	// hashedEmail is sha256("a@b.co") cut to 8 bytes; every engine must hash alike so values join across sources.
	hashedEmail = "sha256:80305c9bb1bb2480"
	hashedPhone = "sha256:b86df479defad13a"
	hashedOther = "sha256:cb832b17cec2c338"
)

// exchange is one read and its golden.
type exchange struct {
	name    string
	payload any
	want    string
	issue   int
}

// engine describes how one database expresses the behaviour every engine shares.
type engine struct {
	kind       string
	connection object
	container  string
	// viaDocker replaces host and port when the address is part of a DSN.
	viaDocker object
	setup     []any

	contents    string
	table       string
	description string

	read    exchange
	limited *exchange
	reads   []exchange

	write         any
	writeResult   string
	written       any
	before, after string

	sensitive                any
	redacted, hashed, absent string
}

func (e engine) source(extra object) object {
	source := object{"engine": e.kind}
	maps.Copy(source, e.connection)
	maps.Copy(source, extra)
	return source
}

func (e engine) config() object {
	named := object{
		sourceWritable: e.source(object{"description": "the writable one"}),
		sourceReadonly: e.source(object{"readonly": true}),
		sourceRedact:   e.source(object{"pii": true}),
		sourceHash:     e.source(object{"pii": object{"mode": "hash"}}),
		sourceDrop:     e.source(object{"pii": object{"mode": "drop"}}),
	}
	if e.container != "" {
		viaDocker := e.source(with(e.viaDocker, "docker", object{"container": e.container}))
		delete(viaDocker, "host")
		delete(viaDocker, "port")
		named[sourceDocker] = viaDocker
	}
	return sources(named)
}

func (e engine) listing() string {
	entry := func(name string, readonly, pii bool) string {
		return fmt.Sprintf(`{"name":%q,"engine":%q,"readonly":%t,"remote":false,"pii":%t}`, name, e.kind, readonly, pii)
	}
	docker := ""
	if e.container != "" {
		docker = entry(sourceDocker, false, false) + ","
	}
	return `{"sources":[` + docker +
		entry(sourceDrop, false, true) + "," +
		entry(sourceHash, false, true) + "," +
		entry(sourceReadonly, true, false) + "," +
		entry(sourceRedact, false, true) + "," +
		fmt.Sprintf(`{"name":%q,"engine":%q,"description":"the writable one","readonly":false,"remote":false,"pii":false}`, sourceWritable, e.kind) + `]}`
}

const pinged = `{"ok":true,"latency_ms":"$any"}`

// run sets the engine up, checks everything engines have in common and returns the session for the checks of one engine.
func (e engine) run(t *testing.T) *session {
	t.Helper()
	s := startConfigured(t, e.config())
	for _, payload := range e.setup {
		if _, err := s.succeed(toolExecute, onSource(sourceWritable, payload)); err != nil {
			t.Fatalf("set up with %.300s: %v", payload, err)
		}
	}

	runChecks(
		t,
		s.expects("list_sources", toolListSources, object{}, e.listing()),
		s.expects("ping", toolPing, object{"source": sourceWritable}, pinged),
		s.expects("ping readonly", toolPing, object{"source": sourceReadonly}, pinged),
		s.expects("schema lists the contents", toolSchema, object{"source": sourceWritable}, e.contents),
		s.expects("schema describes one table", toolSchema, object{"source": sourceWritable, "table": e.table}, e.description),
		s.refuses("schema of an unknown source", toolSchema, object{"source": "missing"}, "missing", sourceWritable),
		s.expects("query", toolQuery, onSource(sourceWritable, e.read.payload), e.read.want),
		s.expects("query readonly", toolQuery, onSource(sourceReadonly, e.read.payload), e.read.want),
	)
	if e.container != "" {
		runChecks(t, s.expects("query through the docker block", toolQuery, onSource(sourceDocker, e.read.payload), e.read.want))
	}
	if structured, ok := e.read.payload.(jsontext.Value); ok {
		runChecks(t, s.expects("query given as JSON text", toolQuery, onSource(sourceWritable, string(structured)), e.read.want))
	}
	if e.limited != nil {
		runChecks(t, s.expects("query with a limit", toolQuery, with(onSource(sourceWritable, e.limited.payload), "limit", 1), e.limited.want))
	}
	for _, read := range e.reads {
		runChecks(t, s.expects("query "+read.name, toolQuery, onSource(sourceWritable, read.payload), read.want).forIssue(read.issue))
	}
	e.checkWrites(t, s)
	runChecks(
		t,
		s.expects("pii redact", toolQuery, onSource(sourceRedact, e.sensitive), e.redacted),
		s.expects("pii hash", toolQuery, onSource(sourceHash, e.sensitive), e.hashed),
		s.expects("pii drop", toolQuery, onSource(sourceDrop, e.sensitive), e.absent),
	)
	return s
}

func (e engine) checkWrites(t *testing.T, s *session) {
	t.Helper()
	locked := startConfigured(t, e.config(), flagReadOnly)
	runChecks(
		t,
		s.refuses("query refuses a write", toolQuery, onSource(sourceWritable, e.write), toolExecute),
		s.refuses("execute refuses a readonly source", toolExecute, onSource(sourceReadonly, e.write), "read-only"),
		locked.refuses("execute refuses under --read-only", toolExecute, onSource(sourceWritable, e.write), "read-only"),
		locked.expects("query under --read-only", toolQuery, onSource(sourceWritable, e.read.payload), e.read.want),
		s.expects("refused writes changed nothing", toolQuery, onSource(sourceWritable, e.written), e.before),
		s.expects("execute writes", toolExecute, onSource(sourceWritable, e.write), e.writeResult),
		s.expects("the write is visible", toolQuery, onSource(sourceWritable, e.written), e.after),
	)
}
