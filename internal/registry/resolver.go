package registry

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/stubbedev/ds-mcp/internal/config"
)

type ConfigLoader interface {
	Load(path string) (*config.Config, error)
}

var errClosed = errors.New("the source registries are closed")

type Resolver struct {
	loader  ConfigLoader
	factory Factory
	log     *slog.Logger
	retired sync.WaitGroup

	mu         sync.Mutex
	closed     bool
	global     *shared
	workspaces map[string]*workspace
}

// NewResolver takes a nil global when only workspace configs supply sources.
func NewResolver(global *config.Config, loader ConfigLoader, factory Factory, log *slog.Logger) *Resolver {
	r := &Resolver{loader: loader, factory: factory, log: log, workspaces: map[string]*workspace{}}
	if global != nil {
		r.global = share(New(global, factory), log)
	}
	return r
}

// Global returns nil when there is no global config.
func (r *Resolver) Global() (*Lease, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errClosed
	}
	if r.global == nil {
		return nil, nil
	}
	return r.global.lease(), nil
}

// ForRoots leases the registry of the first root with a workspace config, or
// returns nil when no root has one.
func (r *Resolver) ForRoots(ctx context.Context, roots []string) (*Lease, error) {
	for _, root := range roots {
		w, err := r.workspace(root)
		if err != nil {
			return nil, err
		}
		if w == nil {
			continue
		}
		lease, err := r.leaseWorkspace(ctx, w)
		if lease != nil || err != nil {
			return lease, err
		}
	}
	return nil, nil
}

func (r *Resolver) Close() error {
	r.mu.Lock()
	r.closed = true
	global, workspaces := r.global, r.workspaces
	r.global, r.workspaces = nil, nil
	r.mu.Unlock()

	var errs []error
	if global != nil {
		errs = append(errs, global.drop())
	}
	for _, w := range workspaces {
		errs = append(errs, w.close())
	}
	r.retired.Wait()
	return errors.Join(errs...)
}

func (r *Resolver) workspace(root string) (*workspace, error) {
	path := filepath.Join(root, config.WorkspaceFileName)
	r.mu.Lock()
	known, closed := r.workspaces[path], r.closed
	r.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	if known != nil {
		return known, nil
	}
	state, err := stateOf(path)
	if err != nil || !state.exists {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errClosed
	}
	w := r.workspaces[path]
	if w == nil {
		w = &workspace{path: path, turn: make(chan struct{}, 1)}
		r.workspaces[path] = w
	}
	return w, nil
}

func (r *Resolver) leaseWorkspace(ctx context.Context, w *workspace) (*Lease, error) {
	select {
	case w.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for config %s to load: %w", w.path, ctx.Err())
	}
	defer func() { <-w.turn }()
	if w.closed {
		return nil, errClosed
	}
	files, err := w.observe()
	if err != nil {
		return nil, err
	}
	if !files.config.exists {
		r.retire(w.current)
		w.current = nil
		return nil, nil
	}
	if w.current == nil || w.files != files {
		cfg, err := r.loader.Load(w.path)
		if err != nil {
			return nil, err
		}
		r.retire(w.current)
		w.current, w.files = share(New(cfg, r.factory), r.log), files
	}
	return w.current.lease(), nil
}

func (r *Resolver) retire(old *shared) {
	if old != nil {
		r.retired.Go(old.dropLogged)
	}
}

type workspace struct {
	path    string
	turn    chan struct{}
	files   workspaceFiles
	current *shared
	closed  bool
}

func (w *workspace) observe() (workspaceFiles, error) {
	cfg, err := stateOf(w.path)
	if err != nil {
		return workspaceFiles{}, err
	}
	dotenv, err := stateOf(filepath.Join(filepath.Dir(w.path), config.DotenvFileName))
	return workspaceFiles{config: cfg, dotenv: dotenv}, err
}

func (w *workspace) close() error {
	w.turn <- struct{}{}
	defer func() { <-w.turn }()
	w.closed = true
	if w.current == nil {
		return nil
	}
	return w.current.drop()
}

type workspaceFiles struct{ config, dotenv fileState }

type fileState struct {
	exists   bool
	modified int64
	size     int64
}

func stateOf(path string) (fileState, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, fmt.Errorf("check for a workspace config: %w", err)
	}
	return fileState{exists: true, modified: info.ModTime().UnixNano(), size: info.Size()}, nil
}
