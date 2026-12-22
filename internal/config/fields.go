package config

// Member names of the config file; errors, DS_MCP_* variables and results use the same names.
const (
	FieldSources             = "sources"
	FieldQueryTimeoutSeconds = "query_timeout_seconds"

	FieldHTTPAddr = "addr"

	FieldEngine                = "engine"
	FieldDescription           = "description"
	FieldReadOnly              = "readonly"
	FieldPII                   = "pii"
	FieldDSN                   = "dsn"
	FieldURI                   = "uri"
	FieldHost                  = "host"
	FieldPort                  = "port"
	FieldUser                  = "user"
	FieldPassword              = "password"
	FieldAPIKey                = "api_key"
	FieldDatabase              = "database"
	FieldPath                  = "path"
	FieldDefaultDatabase       = "default_database"
	FieldConnectTimeoutSeconds = "connect_timeout_seconds"
	FieldSSH                   = "ssh"
	FieldDocker                = "docker"

	FieldIdentityFile          = "identity_file"
	FieldPassphrase            = "passphrase"
	FieldUseAgent              = "use_agent"
	FieldKnownHostsFile        = "known_hosts_file"
	FieldInsecureIgnoreHostKey = "insecure_ignore_host_key"

	FieldContainer = "container"

	FieldPIIColumns = "columns"
	FieldPIIValues  = "values"
	FieldPIIMode    = "mode"
)
