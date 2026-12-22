package sqlite

import (
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	parameterMode      = "mode"
	parameterCache     = "cache"
	parameterImmutable = "immutable"
	parameterVFS       = "vfs"
	parameterPragma    = "_pragma"
	parameterErrorCode = "_error_rc"

	modeReadOnly  = "ro"
	modeReadWrite = "rw"
	modeCreate    = "rwc"
	modeMemory    = "memory"

	cacheShared  = "shared"
	cachePrivate = "private"

	enabled = "1"

	schemePrefix = "sqlite:"
	uriPrefix    = "file:"
	inMemory     = ":memory:"

	foreignKeys = "foreign_keys(1)"
	busyTimeout = "busy_timeout(5000)"
	queryOnly   = "query_only(1)"
)

// memoryDatabases counts the databases in memory: the connections of one
// source share a database, two sources do not.
var memoryDatabases atomic.Uint64

type options struct {
	file      string
	mode      string
	cache     string
	immutable bool
	vfs       string
	readOnly  bool
}

func newOptions(cfg config.Source) (options, error) {
	o := options{file: cfg.Path, mode: modeReadWrite, readOnly: cfg.ReadOnly}
	if cfg.DSN != "" {
		if err := o.applyDSN(cfg.DSN); err != nil {
			return options{}, fmt.Errorf("parse the sqlite dsn: %w", err)
		}
	}
	if o.file == inMemory {
		o.mode = modeMemory
	}
	if o.mode == modeMemory && o.cache != cachePrivate {
		o.cache = cacheShared
		o.file = fmt.Sprintf("ds-mcp-memory-%d", memoryDatabases.Add(1))
	}
	return o, nil
}

func (o *options) applyDSN(dsn string) error {
	path := strings.TrimPrefix(strings.TrimPrefix(dsn, schemePrefix), "//")
	path, query, _ := strings.Cut(path, "?")
	o.file = sql.Unescape(path)
	for _, parameter := range sql.ParseParameters(query) {
		if err := o.apply(parameter); err != nil {
			return err
		}
	}
	return nil
}

var (
	modes  = map[string]string{modeReadOnly: modeReadOnly, modeReadWrite: modeReadWrite, modeCreate: modeCreate, modeMemory: modeMemory}
	caches = map[string]string{cacheShared: cacheShared, cachePrivate: cachePrivate}
)

func (o *options) apply(p sql.Parameter) (err error) {
	switch p.Name {
	case parameterMode:
		o.mode, err = sql.Choose(p, modes)
	case parameterCache:
		o.cache, err = sql.Choose(p, caches)
	case parameterImmutable:
		immutable, known := config.ParseBool(p.Value)
		if !known {
			return p.Invalid()
		}
		o.immutable = immutable
	case parameterVFS:
		o.vfs = p.Value
	default:
		err = fmt.Errorf("unknown parameter %q", p.Name)
	}
	return err
}

// uri keeps a path that already is a SQLite URI, which SQLite then reads itself.
func (o options) uri() string {
	parameters := url.Values{
		parameterPragma:    {busyTimeout, foreignKeys},
		parameterErrorCode: {enabled},
		parameterMode:      {o.mode},
	}
	if o.readOnly {
		parameters.Add(parameterPragma, queryOnly)
		if o.mode != modeMemory {
			parameters.Set(parameterMode, modeReadOnly)
		}
	}
	if o.cache != "" {
		parameters.Set(parameterCache, o.cache)
	}
	if o.immutable {
		parameters.Set(parameterImmutable, enabled)
	}
	if o.vfs != "" {
		parameters.Set(parameterVFS, o.vfs)
	}
	name, separator := o.file, "?"
	if !strings.HasPrefix(name, uriPrefix) {
		name = uriPrefix + url.PathEscape(name)
	} else if strings.Contains(name, separator) {
		separator = "&"
	}
	return name + separator + parameters.Encode()
}
