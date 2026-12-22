package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/joho/godotenv"
)

const (
	AppName        = "ds-mcp"
	DotenvFileName = ".env"

	logSource = "source"
)

type Loader struct {
	env          Environment
	log          *slog.Logger
	readOnly     bool
	queryTimeout *uint32
}

func NewLoader(env Environment, log *slog.Logger, readOnly bool) (*Loader, error) {
	fromEnv, err := env.readOnly()
	if err != nil {
		return nil, err
	}
	queryTimeout, err := env.queryTimeoutSeconds()
	if err != nil {
		return nil, err
	}
	return &Loader{env: env, log: log, readOnly: readOnly || fromEnv, queryTimeout: queryTimeout}, nil
}

func (l *Loader) Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the user names the config file
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	dir := filepath.Dir(path)
	dotenvPath := filepath.Join(dir, DotenvFileName)
	dotenv, err := readDotenv(dotenvPath)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	cfg, err := parse(raw, variables{env: l.env, dotenv: dotenv})
	if err != nil {
		return nil, fmt.Errorf("config %s (${VAR} values come from the process environment or %s): %w", path, dotenvPath, err)
	}
	for name, src := range cfg.Sources {
		src.resolvePaths(dir)
		cfg.Sources[name] = src
	}
	return l.applyDefaults(cfg), nil
}

// LoadGlobal returns nil when there is no global config: only workspace configs supply sources.
func (l *Loader) LoadGlobal(path string) (*Config, error) {
	fromEnv, err := l.env.config()
	if err != nil {
		return nil, err
	}
	fromFile, err := l.loadGlobalFile(path)
	if err != nil {
		return nil, err
	}
	switch {
	case fromFile == nil && fromEnv == nil:
		l.log.Warn("no global config found; running in roots-only mode (clients need a " +
			WorkspaceFileName + " in a workspace root)")
		return nil, nil
	case fromFile == nil:
		return l.applyDefaults(fromEnv), nil
	case fromEnv != nil:
		l.merge(fromFile, l.applyDefaults(fromEnv))
	}
	return fromFile, nil
}

func (l *Loader) loadGlobalFile(path string) (*Config, error) {
	if path == "" {
		path, _ = l.env.nonBlank(envConfig)
	}
	if path != "" {
		return l.Load(path)
	}
	for _, candidate := range l.env.globalPaths() {
		cfg, err := l.Load(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return cfg, err
	}
	return nil, nil
}

func (l *Loader) merge(file, env *Config) {
	for _, name := range env.names() {
		if _, clash := file.Sources[name]; clash {
			l.log.Warn("the environment overrides the config file source of the same name", logSource, name)
		}
		file.Sources[name] = env.Sources[name]
	}
}

// applyDefaults applies what the command line and the environment say about every config.
func (l *Loader) applyDefaults(cfg *Config) *Config {
	if cfg.QueryTimeoutSeconds == nil {
		cfg.QueryTimeoutSeconds = l.queryTimeout
	}
	if !l.readOnly {
		return cfg
	}
	for name, src := range cfg.Sources {
		src.ReadOnly = true
		cfg.Sources[name] = src
	}
	return cfg
}

func (e Environment) globalPaths() []string {
	var dirs []string
	if xdg, ok := e.Lookup("XDG_CONFIG_HOME"); ok && filepath.IsAbs(xdg) {
		dirs = append(dirs, xdg)
	} else if home, err := e.HomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".config"))
	}
	if platform, err := e.ConfigDir(); err == nil && !slices.Contains(dirs, filepath.Clean(platform)) {
		dirs = append(dirs, platform)
	}
	paths := make([]string, len(dirs))
	for i, dir := range dirs {
		paths[i] = filepath.Join(dir, AppName, "config.json")
	}
	return paths
}

func readDotenv(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the path is fixed beside the config file
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read variables: %w", err)
	}
	values, err := godotenv.UnmarshalBytes(raw)
	if _, unnamed := values[""]; err != nil || unnamed {
		// godotenv quotes the rest of the file in its errors, which would leak secrets.
		return nil, fmt.Errorf("%s is malformed: every line must be NAME=value or a comment", path)
	}
	return values, nil
}
