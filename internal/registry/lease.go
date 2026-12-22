package registry

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/stubbedev/ds-mcp/internal/logattr"
)

// Lease keeps the sources of a registry open until Release.
type Lease struct {
	Registry *Registry
	release  func()
}

func (l *Lease) Release() { l.release() }

type shared struct {
	registry *Registry
	log      *slog.Logger
	holders  atomic.Int64
}

func share(registry *Registry, log *slog.Logger) *shared {
	s := &shared{registry: registry, log: log}
	s.holders.Store(1)
	return s
}

func (s *shared) lease() *Lease {
	s.holders.Add(1)
	return &Lease{Registry: s.registry, release: sync.OnceFunc(s.dropLogged)}
}

func (s *shared) drop() error {
	if s.holders.Add(-1) > 0 {
		return nil
	}
	return s.registry.Close()
}

func (s *shared) dropLogged() {
	if err := s.drop(); err != nil {
		s.log.Error("close an unused registry", logattr.Error(err))
	}
}
