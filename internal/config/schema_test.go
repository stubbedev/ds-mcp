package config

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

const repositoryRoot = "../.."

func generatedSchema(t *testing.T) []byte {
	t.Helper()
	raw, err := Schema()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func validator(t *testing.T) func(raw string) error {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal(generatedSchema(t), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return func(raw string) error {
		var instance any
		if err := json.Unmarshal([]byte(raw), &instance); err != nil {
			t.Fatal(err)
		}
		return resolved.Validate(instance)
	}
}

func TestCommittedSchemaIsCurrent(t *testing.T) {
	t.Parallel()
	committed, err := os.ReadFile(filepath.Join(repositoryRoot, SchemaFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, generatedSchema(t)) {
		t.Errorf("%s is stale; run `ds-mcp gen-schema` in the repository root", SchemaFileName)
	}
}

func TestEveryPropertyIsDescribed(t *testing.T) {
	t.Parallel()
	var root jsonschema.Schema
	if err := json.Unmarshal(generatedSchema(t), &root); err != nil {
		t.Fatal(err)
	}
	described := 0
	check := func(owner string, s *jsonschema.Schema) {
		for name, property := range s.Properties {
			described++
			if property.Description == "" {
				t.Errorf("%s.%s has no description", owner, name)
			}
		}
	}
	check("Config", &root)
	for name, definition := range root.Defs {
		check(name, definition)
	}
	if want := len(descriptions) + 1; described != want {
		t.Errorf("the schema has %d properties, %d are described (uri included)", described, want)
	}
}

func TestExampleConfigLoadsAndValidates(t *testing.T) {
	t.Parallel()
	path := filepath.Join(repositoryRoot, "config.example.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validator(t)(string(raw)); err != nil {
		t.Error(err)
	}
	env := testEnvironment(nil)
	env.Lookup = func(name string) (string, bool) { return "value of " + name, true }
	cfg, err := parse(raw, variables{env: env})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sources["search"]; got.DSN != "https://es.example.com:9200" || got.APIKey != "value of ES_API_KEY" {
		t.Errorf("search = %+v", got)
	}
}

func TestSchemaAgreesWithTheParser(t *testing.T) {
	t.Parallel()
	validate := validator(t)
	for name, tc := range map[string]struct {
		raw   string
		valid bool
	}{
		"minimal":           {minimal("mysql", ""), true},
		"pii short form":    {minimal("mysql", `,"pii":false`), true},
		"pii long form":     {minimal("mysql", `,"pii":{"values":["iban"],"mode":"drop"}`), true},
		"uri":               {minimal("mongodb", `,"uri":"mongodb://h"`), true},
		"ssh":               {minimal("mysql", `,"ssh":{"host":"h","user":"u"}`), true},
		"dsn and uri":       {minimal("mysql", `,"dsn":"a","uri":"b"`), false},
		"unknown field":     {minimal("mysql", `,"nope":1`), false},
		"unknown engine":    {minimal("duckdb", ""), false},
		"unknown detector":  {minimal("mysql", `,"pii":{"values":["nope"]}`), false},
		"unknown mode":      {minimal("mysql", `,"pii":{"mode":"nope"}`), false},
		"missing engine":    {`{"sources":{"s":{}}}`, false},
		"missing ssh user":  {minimal("mysql", `,"ssh":{"host":"h"}`), false},
		"missing container": {minimal("mysql", `,"docker":{}`), false},
		"port range":        {minimal("mysql", `,"port":70000`), false},
		"no sources":        {strings.Replace(minimal("mysql", ""), `"s":{"engine":"mysql"}`, "", 1), false},
		"sources omitted":   {`{}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, parseErr := parseWith(tc.raw, nil)
			schemaErr := validate(tc.raw)
			if (parseErr == nil) != tc.valid || (schemaErr == nil) != tc.valid {
				t.Errorf("want valid=%t; parser: %v; schema: %v", tc.valid, parseErr, schemaErr)
			}
		})
	}
}
