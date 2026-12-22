// Package config loads, validates and describes the ds-mcp configuration.
package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"time"
)

const (
	WorkspaceFileName = ".ds-mcp.json"
	DefaultHost       = "127.0.0.1"
	Localhost         = "localhost"
)

const (
	defaultHTTPAddr              = DefaultHost + ":7100"
	defaultHTTPPath              = "/mcp"
	defaultSSHPort        uint16 = 22
	defaultQueryTimeout   uint32 = 30
	defaultConnectTimeout uint32 = 10
)

type Config struct {
	Schema              string            `json:"$schema"`
	HTTP                HTTP              `json:"http"`
	QueryTimeoutSeconds *uint32           `json:"query_timeout_seconds"`
	Sources             map[string]Source `json:"sources" jsonschema:"required"`
}

type HTTP struct {
	Addr           string   `json:"addr"`
	Path           string   `json:"path"`
	Stateless      bool     `json:"stateless"`
	JSONResponse   bool     `json:"json_response"`
	AllowedOrigins []string `json:"allowed_origins"`
}

type Source struct {
	Engine                Engine    `json:"engine" jsonschema:"required"`
	Description           string    `json:"description"`
	ReadOnly              bool      `json:"readonly"`
	PII                   *PIIRules `json:"pii"`
	DSN                   string    `json:"dsn"`
	Host                  string    `json:"host"`
	Port                  uint16    `json:"port"`
	User                  string    `json:"user"`
	Password              string    `json:"password"`
	APIKey                string    `json:"api_key"`
	Database              string    `json:"database"`
	Path                  string    `json:"path"`
	DefaultDatabase       string    `json:"default_database"`
	ConnectTimeoutSeconds *uint32   `json:"connect_timeout_seconds"`
	SSH                   *SSH      `json:"ssh"`
	Docker                *Docker   `json:"docker"`
}

type Docker struct {
	Container string `json:"container" jsonschema:"required"`
	Port      uint16 `json:"port"`
}

type SSH struct {
	Host                  string `json:"host" jsonschema:"required"`
	Port                  uint16 `json:"port"`
	User                  string `json:"user" jsonschema:"required"`
	Password              string `json:"password"`
	IdentityFile          string `json:"identity_file"`
	Passphrase            string `json:"passphrase"`
	UseAgent              bool   `json:"use_agent"`
	KnownHostsFile        string `json:"known_hosts_file"`
	InsecureIgnoreHostKey bool   `json:"insecure_ignore_host_key"`
}

func (c *Config) names() []string { return slices.Sorted(maps.Keys(c.Sources)) }

func (c *Config) QueryTimeout() time.Duration {
	return secondsOr(c.QueryTimeoutSeconds, defaultQueryTimeout)
}

func (s Source) ConnectTimeout() time.Duration {
	return secondsOr(s.ConnectTimeoutSeconds, defaultConnectTimeout)
}

func secondsOr(configured *uint32, fallback uint32) time.Duration {
	if configured == nil {
		return time.Duration(fallback) * time.Second
	}
	return time.Duration(*configured) * time.Second
}

func DefaultHTTP() HTTP { return HTTP{}.withDefaults() }

func (h HTTP) withDefaults() HTTP {
	if h.Addr == "" {
		h.Addr = defaultHTTPAddr
	}
	if h.Path == "" {
		h.Path = defaultHTTPPath
	}
	return h
}

func (s *Source) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	type Fields Source
	wire := struct {
		*Fields
		URI string     `json:"uri"`
		PII piiSetting `json:"pii"`
	}{Fields: (*Fields)(s)}
	if err := json.UnmarshalDecode(dec, &wire); err != nil {
		return err
	}
	s.PII = wire.PII.rules
	if wire.URI == "" {
		return nil
	}
	if s.DSN != "" {
		return errors.New("`uri` is an alias of `dsn`; set only one of them")
	}
	s.DSN = wire.URI
	return nil
}

func parse(raw []byte, vars variables) (*Config, error) {
	var cfg Config
	if err := unmarshalStrict(raw, &cfg); err != nil {
		return nil, err
	}
	cfg.HTTP = cfg.HTTP.withDefaults()
	for _, name := range cfg.names() {
		src := cfg.Sources[name]
		if src.SSH != nil && src.SSH.Port == 0 {
			src.SSH.Port = defaultSSHPort
		}
		if err := src.expand(vars); err != nil {
			return nil, sourceError(name, err)
		}
		cfg.Sources[name] = src
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func unmarshalStrict(raw []byte, out any) error {
	err := json.Unmarshal(raw, out, json.RejectUnknownMembers(true))
	if semantic, ok := errors.AsType[*json.SemanticError](err); ok {
		semantic.JSONValue = nil
	}
	return err
}
