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

const (
	mysqlPort         = 3306
	postgresPort      = 5432
	mssqlPort         = 1433
	clickHousePort    = 8123
	redisPort         = 6379
	mongoPort         = 27017
	elasticsearchPort = 9200
	qdrantPort        = 6333
)

var defaultPorts = map[Engine]uint16{
	MySQL:         mysqlPort,
	MariaDB:       mysqlPort,
	Postgres:      postgresPort,
	SQLite:        0,
	MSSQL:         mssqlPort,
	ClickHouse:    clickHousePort,
	Redis:         redisPort,
	Valkey:        redisPort,
	MongoDB:       mongoPort,
	Elasticsearch: elasticsearchPort,
	OpenSearch:    elasticsearchPort,
	Qdrant:        qdrantPort,
}

func (e Engine) DefaultPort() uint16 { return defaultPorts[e] }

func engines() []Engine { return slices.Sorted(maps.Keys(defaultPorts)) }

func (e *Engine) UnmarshalText(text []byte) error {
	return parseName(e, text, engines(), FieldEngine)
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
