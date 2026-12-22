package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	methodToolsCall     = "tools/call"
	methodResourcesList = "resources/list"
	methodResourcesRead = "resources/read"
	methodPromptsList   = "prompts/list"
	methodPromptsGet    = "prompts/get"
	methodSetLogLevel   = "logging/setLevel"
	methodListen        = "subscriptions/listen"
)

var errPanicked = errors.New("internal error: the request crashed; the server log has the stack trace")

// recoverPanics keeps the panic value out of the log because it may quote data.
func recoverPanics(log *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (answer mcp.Result, err error) {
			defer func() {
				value := recover()
				if value == nil {
					return
				}
				log.Error("a request crashed", "method", method, "panic", fmt.Sprintf("%T", value), "stack", string(debug.Stack()))
				if method == methodToolsCall {
					answer, err = failure(errPanicked), nil
					return
				}
				answer, err = nil, protocolError(jsonrpc.CodeInternalError, errPanicked)
			}()
			return next(ctx, method, req)
		}
	}
}

// refuseUnoffered answers for features the SDK serves empty although the server does not advertise them.
func refuseUnoffered(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case methodPromptsList, methodPromptsGet, methodSetLogLevel:
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: method}
		default:
			return next(ctx, method, req)
		}
	}
}

func protocolError(code int64, err error) error {
	return &jsonrpc.Error{Code: code, Message: err.Error()}
}
