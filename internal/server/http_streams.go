package server

import (
	"context"
	"net/http"
	"sync"
)

// eventStreams ends the open event streams at shutdown, but only after the
// last call: a client that loses its stream may give up on its calls too.
type eventStreams struct {
	open context.Context //nolint:containedctx // it outlives every request
	end  context.CancelFunc

	mu       sync.Mutex
	calls    int
	stopping bool
}

func newEventStreams() *eventStreams {
	s := new(eventStreams)
	s.open, s.end = context.WithCancel(context.Background())
	return s
}

// admit counts a call or ties a stream to s until done is called.
func (s *eventStreams) admit(r *http.Request) (admitted *http.Request, done func()) {
	if !isStream(r) {
		s.mu.Lock()
		s.calls++
		s.mu.Unlock()
		return r, s.callEnded
	}
	ctx, cancel := context.WithCancel(r.Context())
	release := context.AfterFunc(s.open, cancel)
	return r.WithContext(ctx), func() {
		release()
		cancel()
	}
}

// isStream reports whether r stays open for as long as the client listens, not just for one call.
func isStream(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Header.Get(headerMethod) == methodListen
}

func (s *eventStreams) callEnded() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls--
	s.endIfIdle()
}

func (s *eventStreams) endAfterCalls() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	s.endIfIdle()
}

func (s *eventStreams) endIfIdle() {
	if s.stopping && s.calls == 0 {
		s.end()
	}
}
