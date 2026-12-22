package server

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	toolListSources = "list_sources"
	toolPing        = "ping"
	toolSchema      = "schema"
	toolQuery       = "query"
	toolExecute     = "execute"
)

const memberLatency = "latency_ms"

const describeDatabase = "Database override: for MongoDB the database name (defaults to the\n" +
	"source's `default_database`); for Redis/Valkey the numeric db index\n" +
	"(defaults to the source's configured db, else 0)."

const describeREST = "- Elasticsearch/OpenSearch/Qdrant: a REST request document, e.g.\n"

type (
	noArgs     struct{}
	sourceArgs struct {
		Source string `json:"source"`
	}
	schemaArgs struct {
		sourceArgs
		Database string `json:"database,omitzero"`
		Table    string `json:"table,omitzero"`
	}
	executeArgs struct {
		sourceArgs
		Query    jsontext.Value `json:"query"`
		Database string         `json:"database,omitzero"`
	}
	queryArgs struct {
		executeArgs
		Limit *uint `json:"limit,omitzero"`
	}
)

func (a executeArgs) request(limit *uint) source.Request {
	return source.Request{Query: a.Query, Database: a.Database, Limit: rowLimit(limit)}
}

type tool struct {
	definition *mcp.Tool
	handler    func(*client) mcp.ToolHandler
}

// documentation describes the arguments of a tool in the order its type declares them.
type documentation struct {
	tool      string
	arguments []string
}

var reads, writes = &mcp.ToolAnnotations{ReadOnlyHint: true}, &mcp.ToolAnnotations{DestructiveHint: new(true)}

var tools = []tool{
	define(toolListSources, reads, (*client).listSources, documentation{
		tool: "List the configured data sources: name, engine, description, readonly and remote flags. Call this first to pick the right source.",
	}),
	define(toolPing, reads, (*client).ping, documentation{
		tool: "Check connectivity to a source. Returns latency in milliseconds; useful to diagnose credentials, tunnels and network before running queries.",
		arguments: []string{
			"Name of the configured source (see `list_sources`).",
		},
	}),
	define(toolSchema, reads, (*client).schema, documentation{
		tool: "Introspect a source. Without `table`: list tables/collections (SQL/mongo), the keyspace (redis), ES/OpenSearch indices, or Qdrant collections. With `table`: describe its columns (SQL), indexes (mongo), a key's type and ttl (redis), ES field mappings, or a Qdrant collection's config.",
		arguments: []string{
			"",
			"Database/schema to inspect; defaults to the source's configured one.",
			"Table/collection (SQL/mongo) or key (redis) to describe. Omit to list\n" +
				"what the source contains.",
		},
	}),
	define(toolQuery, reads, (*client).query, documentation{
		tool: "Run a read against a source. `query` is engine-native: a SQL SELECT/SHOW/DESCRIBE/EXPLAIN string; a MongoDB command document like {\"find\": \"c\", \"filter\": {...}} or {\"aggregate\": \"c\", \"pipeline\": [...]}; a Redis/Valkey command array like [\"GET\", \"k\"]; or an Elasticsearch/OpenSearch/Qdrant REST request document like {\"method\": \"GET\", \"path\": \"/idx/_search\", \"body\": {...}}. Writes are refused here (use execute). Results are capped at `limit` rows/documents with a truncated/has_more flag; paginate with LIMIT/OFFSET (SQL) or skip/limit (mongo). Uniform mongo documents return as SQL-style columns/rows; mixed ones as a documents array. Values too large for one result are cut with a read_more marker — call the read_more tool with the embedded arguments to page through them.",
		arguments: []string{
			"",
			"The read to run, in the source's native form:\n" +
				"- SQL engines: a single SELECT/SHOW/DESCRIBE/EXPLAIN string.\n" +
				"- MongoDB: a command document, e.g. {\"find\": \"widgets\", \"filter\": {\"qty\": {\"$gte\": 1}}}\n" +
				"  or {\"aggregate\": \"widgets\", \"pipeline\": [...]}. Extended JSON is honored.\n" +
				"- Redis/Valkey: a command array, e.g. `[\"GET\", \"widget:1\"]`.\n" +
				describeREST +
				"  `{\"method\": \"GET\", \"path\": \"/widgets/_search\", \"body\": {\"query\": {\"match_all\": {}}}}`\n" +
				"  or `{\"method\": \"POST\", \"path\": \"/collections/widgets/points/search\", \"body\": {...}}`.",
			describeDatabase,
			"Max rows/documents to return (SQL + Mongo find/aggregate). Default " + strconv.Itoa(defaultRowLimit) + ".",
		},
	}),
	define(toolExecute, writes, (*client).execute, documentation{
		tool: "Run a write against a writable source. `query` is engine-native: any SQL statement (INSERT/UPDATE/DELETE/CREATE/ALTER/CREATE INDEX/...), whose RETURNING or OUTPUT rows come back in `returned`; a MongoDB command document like {\"insert\": ...}, {\"update\": ...}, {\"delete\": ...}, {\"createIndexes\": ...}, {\"drop\": ...}; a Redis/Valkey command array like [\"SET\", \"k\", \"v\"]; or an Elasticsearch/OpenSearch/Qdrant REST request document like {\"method\": \"POST\", \"path\": \"/idx/_doc\", \"body\": {...}}. Refused on read-only sources. No implicit guards — a DELETE without a filter deletes everything. Oversized values in the response carry a read_more marker; call the read_more tool with the embedded arguments to page through them.",
		arguments: []string{
			"",
			"The write to run, in the source's native form:\n" +
				"- SQL engines: any statement (INSERT/UPDATE/DELETE/CREATE/ALTER/...).\n" +
				"- MongoDB: a command document, e.g. {\"insert\": \"widgets\", \"documents\": [...]},\n" +
				"  {\"update\": ...}, {\"delete\": ...}, {\"createIndexes\": ...}, {\"drop\": ...}.\n" +
				"- Redis/Valkey: a command array, e.g. `[\"SET\", \"widget:1\", \"sprocket\"]`.\n" +
				describeREST +
				"  `{\"method\": \"POST\", \"path\": \"/widgets/_doc\", \"body\": {...}}` or\n" +
				"  `{\"method\": \"PUT\", \"path\": \"/collections/widgets/points\", \"body\": {...}}`.",
			describeDatabase,
		},
	}),
	define(result.ReadMoreTool, reads, (*client).readMore, documentation{
		tool: "Page through a truncated result. query/execute/schema replace values too large for one result with a `[truncated N chars; read_more {\"id\":\"...\",\"pointer\":\"...\",\"offset\":N}]` marker; pass the embedded arguments here (advance `offset` to page). Returns {value, offset, length, total, has_more} for a window of characters (strings) or items (arrays).",
		arguments: []string{
			`Result id from the ` + "`" + `read_more {\"id\":\"...\"}` + "`" + ` marker in a truncated result.`,
			"JSON Pointer (RFC 6901) to the truncated string/array, copied from the marker.\n" +
				"Omit (or pass \"\") for the result root.",
			"Where to continue reading: characters into a string, items into an array.",
			"How much to read this call (chars/items). Default 4096 for strings,\n" +
				"1000 for arrays; maximum 4096/5000.",
		},
	}),
}

func define[A any](name string, hints *mcp.ToolAnnotations, handle func(*client, context.Context, caller, A) (string, error), docs documentation) tool {
	schema := inputSchema[A](docs.arguments)
	resolved, err := schema.Resolve(nil)
	if err != nil {
		panic(fmt.Errorf("resolve the input schema of %s: %w", name, err))
	}
	return tool{
		definition: &mcp.Tool{Name: name, Description: docs.tool, Annotations: hints, InputSchema: schema},
		handler: func(c *client) mcp.ToolHandler {
			return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args, err := parseArguments[A](req.Params.Arguments, resolved)
				if err != nil {
					return failure(fmt.Errorf("invalid arguments for %s: %w", name, err)), nil
				}
				answer, err := handle(c, ctx, callerOf(req), args)
				if err != nil {
					return failure(err), nil
				}
				return success(answer), nil
			}
		},
	}
}

func inputSchema[A any](descriptions []string) *jsonschema.Schema {
	schema, err := jsonschema.For[A](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[jsontext.Value](): {},
	}})
	if err != nil {
		panic(fmt.Errorf("infer an input schema: %w", err))
	}
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	for i, name := range schema.PropertyOrder {
		property := schema.Properties[name]
		property.Description = descriptions[i]
		if property.Type != "" && !slices.Contains(schema.Required, name) {
			property.Types, property.Type = []string{property.Type, jsontext.KindNull.String()}, ""
		}
	}
	return schema
}

func parseArguments[A any](raw []byte, schema *jsonschema.Resolved) (A, error) {
	var args A
	if kind := jsontext.Value(raw).Kind(); kind == jsontext.KindInvalid || kind == jsontext.KindNull {
		raw = []byte("{}")
	}
	var given map[string]any
	if err := json.Unmarshal(raw, &given); err != nil {
		return args, err
	}
	if err := schema.Validate(given); err != nil {
		return args, err
	}
	return args, json.Unmarshal(raw, &args)
}

type listedSource struct {
	Name        string        `json:"name"`
	Engine      config.Engine `json:"engine"`
	Description string        `json:"description,omitzero"`
	ReadOnly    bool          `json:"readonly"`
	Remote      bool          `json:"remote"`
	PII         bool          `json:"pii"`
}

func (c *client) listSources(ctx context.Context, from caller, _ noArgs) (string, error) {
	lease, err := c.lease(ctx, from)
	if err != nil {
		return "", err
	}
	defer lease.Release()
	infos := lease.Registry.List()
	listing := struct {
		Sources []listedSource `json:"sources"`
	}{make([]listedSource, len(infos))}
	for i, info := range infos {
		listing.Sources[i] = listedSource{
			Name:        info.Name,
			Engine:      info.Engine,
			Description: info.Description,
			ReadOnly:    info.ReadOnly,
			Remote:      info.Remote,
			PII:         info.PII != nil,
		}
	}
	answer, err := json.Marshal(listing)
	if err != nil {
		return "", fmt.Errorf("encode the list of sources: %w", err)
	}
	return string(answer), nil
}

func (c *client) ping(ctx context.Context, from caller, args sourceArgs) (string, error) {
	return c.run(ctx, from, operation{args.Source, anySource, func(ctx context.Context, src source.Source, out *result.Encoder) error {
		start := time.Now()
		if err := src.Ping(ctx); err != nil {
			return err
		}
		out.BeginObject()
		out.Key(okay)
		out.Bool(true)
		out.Key(memberLatency)
		out.Int(time.Since(start).Milliseconds())
		out.EndObject()
		return nil
	}})
}

func (c *client) schema(ctx context.Context, from caller, args schemaArgs) (string, error) {
	return c.run(ctx, from, operation{args.Source, anySource, func(ctx context.Context, src source.Source, out *result.Encoder) error {
		return src.Schema(ctx, args.Database, args.Table, out)
	}})
}

func (c *client) query(ctx context.Context, from caller, args queryArgs) (string, error) {
	return c.run(ctx, from, operation{args.Source, anySource, func(ctx context.Context, src source.Source, out *result.Encoder) error {
		return src.Query(ctx, args.request(args.Limit), out)
	}})
}

func (c *client) execute(ctx context.Context, from caller, args executeArgs) (string, error) {
	return c.run(ctx, from, operation{args.Source, writableSource, func(ctx context.Context, src source.Source, out *result.Encoder) error {
		return src.Execute(ctx, args.request(nil), out)
	}})
}

func (c *client) readMore(_ context.Context, _ caller, args result.ReadMoreArgs) (string, error) {
	page, err := c.results.Page(args)
	return string(page), err
}
