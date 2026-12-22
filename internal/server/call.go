package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	defaultRowLimit = 1000
	maxRowLimit     = 10_000
)

var errQueryTimeout = errors.New("query timeout")

type operation struct {
	source string
	admit  func(registry.Info) error
	run    func(ctx context.Context, src source.Source, out *result.Encoder) error
}

func anySource(registry.Info) error { return nil }

func writableSource(info registry.Info) error {
	if info.ReadOnly {
		return fmt.Errorf("source %q is read-only", info.Name)
	}
	return nil
}

// rejection is a request that did not reach a source. Tools report it as a
// result, resources as a protocol error with its code.
type rejection struct {
	code int64
	error
}

// run is the only way to a source: it applies the timeout, the PII rules and the size caps.
func (c *client) run(ctx context.Context, from caller, op operation) (string, error) {
	lease, err := c.lease(ctx, from)
	if err != nil {
		return "", rejection{jsonrpc.CodeInvalidRequest, err}
	}
	defer lease.Release()
	defer c.freeMemory.Reset(quietPeriod)
	entry, err := lease.Registry.Get(op.source)
	if err != nil {
		return "", rejection{jsonrpc.CodeInvalidParams, err}
	}
	redactor := redactorFor(entry.Info())
	answer, err := c.encode(ctx, op, target{entry, lease.Registry.QueryTimeout(), redactor})
	if err != nil {
		return "", redactError(redactor, err)
	}
	return answer, nil
}

type target struct {
	entry    *registry.Entry
	timeout  time.Duration
	redactor result.Redactor
}

func (c *client) encode(ctx context.Context, op operation, to target) (string, error) {
	if err := op.admit(to.entry.Info()); err != nil {
		return "", err
	}
	src, err := to.entry.Source()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, to.timeout, errQueryTimeout)
	defer cancel()
	out := result.New(to.redactor)
	defer out.Release()
	if err := op.run(ctx, src, out); err != nil {
		if errors.Is(context.Cause(ctx), errQueryTimeout) {
			return "", fmt.Errorf("timed out after %s, the %s limit", to.timeout, config.FieldQueryTimeoutSeconds)
		}
		return "", err
	}
	answer, err := out.Finish(c.results)
	return string(answer), err
}

func redactorFor(info registry.Info) result.Redactor {
	if info.PII == nil {
		return nil
	}
	return pii.New(*info.PII)
}

func redactError(redactor result.Redactor, err error) error {
	if redactor == nil {
		return err
	}
	text, changed := redactor.Text(err.Error())
	if !changed {
		return err
	}
	return errors.New(text)
}

func rowLimit(requested *uint) int {
	if requested == nil {
		return defaultRowLimit
	}
	return int(min(*requested, maxRowLimit))
}

func success(answer string) *mcp.CallToolResult {
	reply := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: answer}}}
	if answer[0] == '{' {
		reply.StructuredContent = json.RawMessage(answer)
	}
	return reply
}

func failure(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}
