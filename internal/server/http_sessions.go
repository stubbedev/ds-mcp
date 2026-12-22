package server

import (
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// httpSessions bounds how many sessions are open and closes them at shutdown.
type httpSessions struct {
	free chan struct{}
	ends sync.WaitGroup

	mu     sync.Mutex
	open   map[*mcp.ServerSession]struct{}
	closed bool
}

func newHTTPSessions(limit int) *httpSessions {
	return &httpSessions{free: make(chan struct{}, limit), open: map[*mcp.ServerSession]struct{}{}}
}

func (s *httpSessions) reserve() bool {
	select {
	case s.free <- struct{}{}:
		return true
	default:
		return false
	}
}

// settle keeps the reservation until the session of own ends, if one was opened.
func (s *httpSessions) settle(own *mcp.Server) {
	opened := false
	for session := range own.Sessions() {
		opened = true
		s.watch(session)
	}
	if !opened {
		<-s.free
	}
}

func (s *httpSessions) watch(session *mcp.ServerSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		go func() { _ = session.Close() }()
		return
	}
	s.open[session] = struct{}{}
	s.ends.Go(func() {
		_ = session.Wait()
		s.mu.Lock()
		delete(s.open, session)
		s.mu.Unlock()
		<-s.free
	})
}

func (s *httpSessions) close() {
	s.mu.Lock()
	s.closed = true
	for session := range s.open {
		s.ends.Go(func() { _ = session.Close() })
	}
	s.mu.Unlock()
	s.ends.Wait()
}
