package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Engine string

const (
	MySQL         Engine = "mysql"
	MariaDB       Engine = "mariadb"
	Postgres      Engine = "postgres"
	SQLite        Engine = "sqlite"
	MSSQL         Engine = "mssql"
	ClickHouse    Engine = "clickhouse"
	Redis         Engine = "redis"
	Valkey        Engine = "valkey"
	MongoDB       Engine = "mongodb"
	Elasticsearch Engine = "elasticsearch"
	OpenSearch    Engine = "opensearch"
	Qdrant        Engine = "qdrant"
)

var defaultPorts = map[Engine]uint16{
	MySQL:         3306,
	MariaDB:       3306,
	Postgres:      5432,
	SQLite:        0,
	MSSQL:         1433,
	ClickHouse:    8123,
	Redis:         6379,
	Valkey:        6379,
	MongoDB:       27017,
	Elasticsearch: 9200,
	OpenSearch:    9200,
	Qdrant:        6333,
}

func (e Engine) DefaultPort() uint16 { return defaultPorts[e] }

func engines() []Engine { return slices.Sorted(maps.Keys(defaultPorts)) }

func (e *Engine) UnmarshalText(text []byte) error {
	return parseName(e, text, engines(), "engine")
}

func (e Engine) usesAPIKey() bool {
	return e == Elasticsearch || e == OpenSearch || e == Qdrant
}

func parseName[T ~string](target *T, text []byte, known []T, kind string) error {
	name := T(text)
	if !slices.Contains(known, name) {
		names := make([]string, len(known))
		for i, k := range known {
			names[i] = string(k)
		}
		return fmt.Errorf("unknown %s %q; known: %s", kind, text, strings.Join(names, ", "))
	}
	*target = name
	return nil
}
