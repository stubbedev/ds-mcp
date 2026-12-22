package config

import (
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/invopop/jsonschema"
)

const SchemaFileName = "config.schema.json"

const schemaString = "string"

//nolint:gosec // field descriptions, not credentials
var descriptions = map[string]string{
	"Config.Schema":              "JSON Schema reference; ignored at runtime.",
	"Config.HTTP":                "HTTP transport settings; only used with `--transport http`.",
	"Config.QueryTimeoutSeconds": "Per-query timeout in seconds.",
	"Config.Sources":             "Named data sources. The map key is the `source` argument MCP clients pass on every tool call.",

	"HTTP.Addr":           "Listen address.",
	"HTTP.Path":           "Path the MCP endpoint is mounted at.",
	"HTTP.Stateless":      "Run without server-side sessions (no server->client requests, so per-workspace roots configs do not work in this mode).",
	"HTTP.JSONResponse":   "Return plain JSON responses instead of SSE streams (stateless only).",
	"HTTP.AllowedOrigins": "Extra Origin/Host values to accept besides localhost. `[\"*\"]` disables the check entirely (put a trusted proxy in front).",

	"Source.Engine":                "Database engine.",
	"Source.Description":           "Free-text description surfaced via `list_sources` so a model can pick the right source unaided.",
	"Source.ReadOnly":              "Refuse all write tools on this source.",
	"Source.PII":                   "Redact sensitive column/field values on the way out. `true` turns on the default column patterns and every value detector in `redact` mode; the object form overrides any part of that. Absent or `false` leaves results untouched.",
	"Source.DSN":                   "Full connection string (engine-native format). Mutually exclusive with host/port/user/password/database. Supports `${ENV_VAR}` expansion. `uri` is accepted as an alias.",
	"Source.Host":                  "Server host name or address. Omitted = localhost.",
	"Source.Port":                  "Server port. Omitted = the engine's default port.",
	"Source.User":                  "User name to authenticate as.",
	"Source.Password":              "Password. Supports `${ENV_VAR}` expansion.",
	"Source.APIKey":                "API key auth (elasticsearch/opensearch/qdrant). Supports `${ENV_VAR}` expansion.",
	"Source.Database":              "Database to connect to.",
	"Source.Path":                  "Database file path (sqlite only). Supports `~` expansion.",
	"Source.DefaultDatabase":       "Default database for document tools (mongodb only).",
	"Source.ConnectTimeoutSeconds": "Connect timeout in seconds.",
	"Source.SSH":                   "SSH tunnel: the database is dialed through this host.",
	"Source.Docker":                "Docker container the database runs in: the published port (or the container IP) is dialed instead of host/port.",

	"Docker.Container": "Container name or id.",
	"Docker.Port":      "Port inside the container; defaults to the engine's default port.",

	"SSH.Host":                  "SSH server host name or address.",
	"SSH.Port":                  "SSH server port.",
	"SSH.User":                  "User name to log in as.",
	"SSH.Password":              "Password auth. Supports `${ENV_VAR}` expansion.",
	"SSH.IdentityFile":          "Private key file. Supports `~` expansion.",
	"SSH.Passphrase":            "Passphrase for the private key. Supports `${ENV_VAR}` expansion.",
	"SSH.UseAgent":              "Use the running ssh-agent (`SSH_AUTH_SOCK`). With no `identity_file`, password or `use_agent` configured, the agent and then ~/.ssh default keys are tried automatically.",
	"SSH.KnownHostsFile":        "`known_hosts` file used for host-key verification. Default `~/.ssh/known_hosts`.",
	"SSH.InsecureIgnoreHostKey": "Skip host-key verification. Do not use outside throwaway environments.",

	"PIIRules.Columns":   "Case-insensitive globs (`*` = any run) matched against the returned column/field name, optionally qualified `table.column`. Omitted = the default set.",
	"PIIRules.Detectors": "Value detectors to run over string values, catching what an innocent column name hides. Omitted = all of them; `[]` = column names only.",
	"PIIRules.Mode":      "What happens to a matching value: `redact` replaces it with `\"[redacted]\"`; `hash` with a stable `sha256:<prefix>`, so equal values still group and join; `drop` removes the column/field from the result.",
}

func Schema() ([]byte, error) {
	reflector := jsonschema.Reflector{
		Anonymous:                  true,
		ExpandedStruct:             true,
		RequiredFromJSONSchemaTags: true,
		Mapper:                     unsignedSchema,
		LookupComment: func(t reflect.Type, field string) string {
			return descriptions[t.Name()+"."+field]
		},
	}
	schema := reflector.Reflect(Config{})
	schema.Title = "ds-mcp configuration"
	raw, err := json.Marshal(schema, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("encode the config schema: %w", err)
	}
	return append(raw, '\n'), nil
}

func unsignedSchema(t reflect.Type) *jsonschema.Schema {
	var limit uint64
	switch t.Kind() {
	case reflect.Uint16:
		limit = math.MaxUint16
	case reflect.Uint32:
		limit = math.MaxUint32
	default:
		return nil
	}
	return &jsonschema.Schema{
		Type:    "integer",
		Minimum: "0",
		Maximum: jsonv1.Number(strconv.FormatUint(limit, 10)),
	}
}

func (Config) JSONSchemaExtend(s *jsonschema.Schema) {
	setDefault(s, FieldQueryTimeoutSeconds, defaultQueryTimeout)
	atLeastOne := uint64(1)
	s.Properties.Value(FieldSources).MinProperties = &atLeastOne
}

func (HTTP) JSONSchemaExtend(s *jsonschema.Schema) {
	setDefault(s, FieldHTTPAddr, defaultHTTPAddr)
	setDefault(s, FieldPath, defaultHTTPPath)
}

func (SSH) JSONSchemaExtend(s *jsonschema.Schema) {
	setDefault(s, FieldPort, defaultSSHPort)
}

func (Source) JSONSchemaExtend(s *jsonschema.Schema) {
	setDefault(s, FieldConnectTimeoutSeconds, defaultConnectTimeout)
	pii := s.Properties.Value(FieldPII)
	s.Properties.Set(FieldPII, &jsonschema.Schema{
		Description: pii.Description,
		AnyOf:       []*jsonschema.Schema{{Type: "boolean"}, {Ref: pii.Ref}},
	})
	s.Properties.Set(FieldURI, &jsonschema.Schema{Type: schemaString, Description: "Alias of `dsn`; set only one of them."})
	s.Not = &jsonschema.Schema{Required: []string{FieldDSN, FieldURI}}
}

func setDefault(s *jsonschema.Schema, property string, value any) {
	target := s.Properties.Value(property)
	target.Default = value
	target.Description += fmt.Sprintf(" Default %v.", value)
}

func (Engine) JSONSchema() *jsonschema.Schema { return enumSchema(engines()) }

func (PIIMode) JSONSchema() *jsonschema.Schema { return enumSchema(piiModes) }

func (Detector) JSONSchema() *jsonschema.Schema { return enumSchema(Detectors) }

func enumSchema[T ~string](names []T) *jsonschema.Schema {
	enum := make([]any, len(names))
	for i, name := range names {
		enum[i] = name
	}
	return &jsonschema.Schema{Type: schemaString, Enum: enum}
}
