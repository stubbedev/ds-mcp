package server

import (
	wirejson "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

type declaredTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema struct {
		Type                 string                    `json:"type"`
		Required             []string                  `json:"required"`
		Properties           map[string]propertySchema `json:"properties"`
		AdditionalProperties any                       `json:"additionalProperties"`
	} `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint    bool  `json:"readOnlyHint"`
		DestructiveHint *bool `json:"destructiveHint"`
	} `json:"annotations"`
}

type propertySchema struct {
	Description string `json:"description"`
	Type        any    `json:"type"`
	Minimum     any    `json:"minimum"`
}

func (p propertySchema) String() string {
	types := []string{fmt.Sprint(p.Type)}
	if many, ok := p.Type.([]any); ok {
		types = nil
		for _, one := range many {
			types = append(types, fmt.Sprint(one))
		}
		slices.Sort(types)
	}
	return fmt.Sprintf("%s min %v: %s", types, p.Minimum, p.Description)
}

func TestToolsMatchVersion042(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/tools-0.4.2.json")
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.NewReplacer(
		`\"ptr\"`, `\"pointer\"`, `\"off\"`, `\"offset\"`,
		"CREATE INDEX/...);", "CREATE INDEX/...), whose RETURNING or OUTPUT rows come back in `returned`;",
	).Replace(string(raw))
	var want, got []declaredTool
	if err := json.Unmarshal([]byte(changed), &want); err != nil {
		t.Fatal(err)
	}
	session := newFixture(t, nil).connect(t, newClient())
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err = json.Marshal(listed.Tools); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("%d tools, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Name != w.Name || g.Description != w.Description {
			t.Errorf("got %s: %s\nwant %s: %s", g.Name, g.Description, w.Name, w.Description)
		}
		if g.InputSchema.Type != w.InputSchema.Type || !slices.Equal(g.InputSchema.Required, w.InputSchema.Required) {
			t.Errorf("%s: schema %+v, want %+v", w.Name, g.InputSchema, w.InputSchema)
		}
		if !maps.EqualFunc(g.InputSchema.Properties, w.InputSchema.Properties, func(a, b propertySchema) bool { return a.String() == b.String() }) {
			t.Errorf("%s: properties\n%s\nwant\n%s", w.Name, g.InputSchema.Properties, w.InputSchema.Properties)
		}
		if g.InputSchema.AdditionalProperties != false {
			t.Errorf("%s does not declare that it refuses unknown arguments", w.Name)
		}
		destructive := g.Annotations.DestructiveHint != nil && *g.Annotations.DestructiveHint
		if g.Annotations.ReadOnlyHint != w.Annotations.ReadOnlyHint || destructive != (w.Annotations.DestructiveHint != nil) {
			t.Errorf("%s: annotations %+v, want %+v", w.Name, g.Annotations, w.Annotations)
		}
	}
}

func TestServerDescribesItself(t *testing.T) {
	t.Parallel()
	got := newFixture(t, nil).connect(t, newClient()).InitializeResult()
	if got.ServerInfo.Name != "ds-mcp" || got.ServerInfo.Version != "1.2.3" || got.Instructions != instructions {
		t.Errorf("got %+v", got)
	}
	capabilities, err := wirejson.Marshal(got.Capabilities)
	if err != nil || string(capabilities) != `{"resources":{},"tools":{}}` {
		t.Errorf("capabilities are %s (%v)", capabilities, err)
	}
}

func TestInvalidArgumentsAreErrorResults(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	for name, tc := range map[string]struct {
		tool     string
		args     any
		mentions string
	}{
		"no arguments":           {toolPing, nil, "source"},
		"null arguments":         {toolPing, jsontext.Value("null"), "source"},
		"a missing argument":     {toolQuery, arguments{"source": "db"}, "query"},
		"an unknown argument":    {toolPing, arguments{"source": "db", "sauce": "db"}, "sauce"},
		"unknown for no-arg":     {toolListSources, arguments{"source": "db"}, "source"},
		"old read_more names":    {result.ReadMoreTool, arguments{"id": "x", "ptr": "/a", "off": 1}, "ptr"},
		"another type":           {toolPing, arguments{"source": 1}, "string"},
		"a negative limit":       {toolQuery, arguments{"source": "db", "query": "limit", "limit": -1}, "limit"},
		"a fractional limit":     {toolQuery, arguments{"source": "db", "query": "limit", "limit": 1.5}, "limit"},
		"a limit for execute":    {toolExecute, arguments{"source": "db", "query": "limit", "limit": 1}, "limit"},
		"an unknown source":      {toolPing, arguments{"source": "x"}, `unknown source "x" (known: db)`},
		"an unknown result id":   {result.ReadMoreTool, arguments{"id": "0123"}, "0123"},
		"arguments of read_more": {result.ReadMoreTool, arguments{}, "id"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text, answer := call(t, session, tc.tool, tc.args)
			if !answer.IsError || !strings.Contains(text, tc.mentions) || answer.StructuredContent != nil {
				t.Errorf("got %q, error: %t", text, answer.IsError)
			}
		})
	}
}

func TestUnknownToolsAndFeaturesAreProtocolErrors(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	_, toolErr := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_tables"})
	_, promptErr := session.ListPrompts(t.Context(), nil)
	for err, code := range map[error]int64{toolErr: jsonrpc.CodeInvalidParams, promptErr: jsonrpc.CodeMethodNotFound} {
		if got, ok := errors.AsType[*jsonrpc.Error](err); !ok || got.Code != code {
			t.Errorf("got %v, want code %d", err, code)
		}
	}
}

func TestRowLimit(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	for _, tc := range []struct {
		tool  string
		limit any
		want  string
	}{
		{toolQuery, nil, "1000"},
		{toolQuery, 0, "0"},
		{toolQuery, 5, "5"},
		{toolQuery, 10_000, "10000"},
		{toolQuery, 10_001, "10000"},
		{toolQuery, uint64(1) << 63, "10000"},
		{toolExecute, nil, "1000"},
	} {
		args := queryOf("limit")
		if tc.tool == toolQuery {
			args["limit"] = tc.limit
		}
		if text, answer := call(t, session, tc.tool, args); text != tc.want || answer.StructuredContent != nil {
			t.Errorf("%s with limit %v: the source got %s, want %s", tc.tool, tc.limit, text, tc.want)
		}
	}
}

func TestOnlyObjectsAreStructured(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	text, answer := call(t, session, toolSchema, arguments{"source": "db", "database": nil, "table": "t"})
	structured, err := json.Marshal(answer.StructuredContent, json.Deterministic(true))
	if err != nil || text != `{"database":"","table":"t"}` {
		t.Errorf("text %s (%v)", text, err)
	}
	if string(structured) != text {
		t.Errorf("structured content is %s", structured)
	}
	if text, _ := call(t, session, toolPing, arguments{"source": "db"}); !strings.HasPrefix(text, `{"ok":true,"latency_ms":`) {
		t.Errorf("ping answered %s", text)
	}
}

func TestListSources(t *testing.T) {
	t.Parallel()
	session := newFixture(t, globalConfig(map[string]config.Source{
		"b": {Engine: config.Redis, ReadOnly: true, SSH: &config.SSH{}, PII: &config.PIIRules{}},
		"a": {Engine: config.MySQL, Description: "first"},
	})).connect(t, newClient())
	const want = `{"sources":[{"name":"a","engine":"mysql","description":"first","readonly":false,"remote":false,"pii":false},` +
		`{"name":"b","engine":"redis","readonly":true,"remote":true,"pii":true}]}`
	if text, _ := call(t, session, toolListSources, arguments{}); text != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
}

func TestReadOnlySourcesRefuseExecute(t *testing.T) {
	t.Parallel()
	session := newFixture(t, globalConfig(map[string]config.Source{"db": {ReadOnly: true}})).connect(t, newClient())
	if text, answer := call(t, session, toolExecute, queryOf("limit")); !answer.IsError || text != `source "db" is read-only` {
		t.Errorf("execute answered %q", text)
	}
	if text, answer := call(t, session, toolQuery, queryOf("limit")); answer.IsError {
		t.Errorf("query failed: %s", text)
	}
}

func TestPIIRulesCoverResultsAndErrors(t *testing.T) {
	t.Parallel()
	session := newFixture(t, globalConfig(map[string]config.Source{
		"db": {PII: &config.PIIRules{Detectors: []config.Detector{config.DetectEmail}, Mode: config.PIIRedact}},
	})).connect(t, newClient())
	for query, want := range map[string]string{
		"email": `"write to [redacted]"`,
		"fail":  "duplicate key [redacted]",
	} {
		if text, _ := call(t, session, toolQuery, queryOf(query)); text != want {
			t.Errorf("%s answered %q, want %q", query, text, want)
		}
	}
}

func TestQueryTimeoutNamesTheLimit(t *testing.T) {
	t.Parallel()
	seconds := uint32(1)
	global := oneSource()
	global.QueryTimeoutSeconds = &seconds
	f := newFixture(t, global)
	text, answer := call(t, f.connect(t, newClient()), toolQuery, queryOf("wait"))
	if !answer.IsError || text != "timed out after 1s, the query_timeout_seconds limit" {
		t.Errorf("got %q", text)
	}
	if cause := receive(t, f.source.stopped, "stopping the query"); !errors.Is(cause, errQueryTimeout) {
		t.Errorf("the query was stopped by %v", cause)
	}
}

func TestACrashIsAnErrorResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSource())
	session := f.connect(t, newClient())
	text, answer := call(t, session, toolQuery, queryOf("panic"))
	if !answer.IsError || text != errPanicked.Error() {
		t.Errorf("got %q", text)
	}
	if log := f.logged.String(); !strings.Contains(log, "fakeSource") || strings.Contains(log, "a@b.co") {
		t.Errorf("want a stack trace without the panic value, logged:\n%s", log)
	}
	if text, _ := call(t, session, toolQuery, queryOf("limit")); text != "1000" {
		t.Errorf("the next call answered %q", text)
	}
	if err := f.resolver.Close(); err != nil {
		t.Error(err)
	}
	receive(t, f.source.closed, "closing the source that crashed")
}

func TestReadMorePagesAStoredResult(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	id := storedID(t, session)
	text, _ := call(t, session, result.ReadMoreTool, arguments{"id": id, "pointer": "/text", "offset": 12280, "length": nil})
	if want := `{"value":"xxxxxxxx","offset":12280,"length":8,"total":12288,"has_more":false}`; text != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
}

func TestResources(t *testing.T) {
	t.Parallel()
	session := newFixture(t, oneSource()).connect(t, newClient())
	listed, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := wirejson.Marshal(listed.Resources)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"description":"Schema overview of source \"db\" (sqlite)","mimeType":"application/json","name":"db-schema","uri":"ds://db/schema"}]`; string(entries) != want {
		t.Errorf("got  %s\nwant %s", entries, want)
	}
	read, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ds://db/schema"})
	if err != nil {
		t.Fatal(err)
	}
	if got := read.Contents[0]; len(read.Contents) != 1 || got.MIMEType != "application/json" || got.URI != "ds://db/schema" || got.Text != `{"database":"","table":""}` {
		t.Errorf("read %+v", got)
	}
	for _, uri := range []string{"ds://x/schema", "http://db/schema", "ds://db"} {
		_, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if got, ok := errors.AsType[*jsonrpc.Error](err); !ok || got.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s: got %v", uri, err)
		}
	}
}
