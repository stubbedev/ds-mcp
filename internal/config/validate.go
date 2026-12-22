package config

import (
	"errors"
	"fmt"
)

func sourceError(name string, err error) error {
	return fmt.Errorf("source %q: %w", name, err)
}

func (c *Config) validate() error {
	if len(c.Sources) == 0 {
		return errors.New("config has no sources")
	}
	for _, name := range c.names() {
		if err := c.Sources[name].validate(); err != nil {
			return sourceError(name, err)
		}
	}
	return nil
}

func (s Source) validate() error {
	if s.Engine == "" {
		return missing(FieldEngine)
	}
	if s.Engine == SQLite {
		if s.Path == "" && s.DSN == "" {
			return fmt.Errorf("%s needs `path`", s.Engine)
		}
		if s.SSH != nil || s.Docker != nil {
			return fmt.Errorf("%s is a local file; ssh/docker make no sense", s.Engine)
		}
	} else {
		if s.DSN != "" && s.Host != "" {
			return errors.New("`dsn` and `host` are mutually exclusive; put the host in the dsn")
		}
		if s.Path != "" {
			return errors.New("`path` is sqlite-only")
		}
	}
	if s.Engine != MongoDB && s.DefaultDatabase != "" {
		return errors.New("`default_database` is mongodb-only; use `database`")
	}
	if s.APIKey != "" && !s.Engine.usesAPIKey() {
		return errors.New("`api_key` is for elasticsearch/opensearch/qdrant only")
	}
	if s.SSH != nil && s.Docker != nil {
		return errors.New("`ssh` and `docker` are mutually exclusive")
	}
	if s.SSH != nil && s.SSH.Host == "" {
		return missing(sshField(FieldHost))
	}
	if s.SSH != nil && s.SSH.User == "" {
		return missing(sshField(FieldUser))
	}
	if s.Docker != nil && s.Docker.Container == "" {
		return missing(FieldDocker + "." + FieldContainer)
	}
	return nil
}

func missing(field string) error {
	return fmt.Errorf("`%s` is required", field)
}

func sshField(name string) string { return FieldSSH + "." + name }
