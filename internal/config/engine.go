package config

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
