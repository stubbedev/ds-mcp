package server

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// headerRequest carries the number of an HTTP request to the call it holds: the
// SDK hands calls the headers of their request but not its context.
const headerRequest = "Ds-Mcp-Request"

// liveRequests cancels a call when the client that waits for it disconnects.
type liveRequests struct {
	last     atomic.Uint64
	contexts sync.Map
}

func (l *liveRequests) track(r *http.Request) (forget func()) {
	number := strconv.FormatUint(l.last.Add(1), 10)
	r.Header.Set(headerRequest, number)
	l.contexts.Store(number, r.Context())
	return func() { l.contexts.Delete(number) }
}

func (l *liveRequests) cancelWithRequest(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		extra := req.GetExtra()
		if extra == nil {
			return next(ctx, method, req)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		waiting, live := l.contexts.Load(extra.Header.Get(headerRequest))
		request, ok := waiting.(context.Context)
		if !live || !ok {
			cancel()
			return next(ctx, method, req)
		}
		defer context.AfterFunc(request, cancel)()
		return next(ctx, method, req)
	}
}
