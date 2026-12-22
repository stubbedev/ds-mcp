// Package registry holds the named sources of a config and picks the registry
// a workspace uses.
package registry

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

type Factory func(name string, cfg config.Source) (source.Source, error)

type Info struct {
	Name        string
	Engine      config.Engine
	Description string
	ReadOnly    bool
	Remote      bool
	PII         *config.PIIRules
}

type Registry struct {
	entries      map[string]*Entry
	names        []string
	queryTimeout time.Duration
}

func New(cfg *config.Config, factory Factory) *Registry {
	r := &Registry{
		entries:      make(map[string]*Entry, len(cfg.Sources)),
		names:        slices.Sorted(maps.Keys(cfg.Sources)),
		queryTimeout: cfg.QueryTimeout(),
	}
	for name, src := range cfg.Sources {
		r.entries[name] = &Entry{
			info: Info{
				Name:        name,
				Engine:      src.Engine,
				Description: src.Description,
				ReadOnly:    src.ReadOnly,
				Remote:      src.SSH != nil,
				PII:         src.PII,
			},
			connect:  func() (source.Source, error) { return factory(name, src) },
			redactor: sync.OnceValue(func() result.Redactor { return redactorOf(src) }),
		}
	}
	return r
}

func (r *Registry) QueryTimeout() time.Duration { return r.queryTimeout }

func (r *Registry) Get(name string) (*Entry, error) {
	entry, ok := r.entries[name]
	if !ok {
		return nil, fmt.Errorf("unknown source %q (known: %s)", name, strings.Join(r.names, ", "))
	}
	return entry, nil
}

func (r *Registry) List() []Info {
	infos := make([]Info, len(r.names))
	for i, name := range r.names {
		infos[i] = r.entries[name].info
	}
	return infos
}

func (r *Registry) Close() error {
	errs := make([]error, len(r.names))
	for i, name := range r.names {
		errs[i] = r.entries[name].close()
	}
	return errors.Join(errs...)
}

func redactorOf(src config.Source) result.Redactor {
	if src.PII == nil {
		return nil
	}
	return pii.New(*src.PII)
}

type Entry struct {
	info     Info
	connect  func() (source.Source, error)
	redactor func() result.Redactor

	mu     sync.Mutex
	source source.Source
	closed bool
}

func (e *Entry) Info() Info { return e.info }

// Redactor returns nil for a source without PII rules.
func (e *Entry) Redactor() result.Redactor { return e.redactor() }

func (e *Entry) Source() (source.Source, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, fmt.Errorf("source %q is closed", e.info.Name)
	}
	if e.source != nil {
		return e.source, nil
	}
	src, err := e.connect()
	if err != nil {
		return nil, fmt.Errorf("open source %q: %w", e.info.Name, err)
	}
	e.source = src
	return src, nil
}

func (e *Entry) close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	if e.source == nil {
		return nil
	}
	src := e.source
	e.source = nil
	if err := src.Close(); err != nil {
		return fmt.Errorf("close source %q: %w", e.info.Name, err)
	}
	return nil
}
