package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const (
	resourceScheme = "ds://"
	resourcePath   = "/schema"
	resourceSuffix = "-schema"
	privateCache   = "private"
)

func (c *client) serveResources(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch req := req.(type) {
		case *mcp.ListResourcesRequest:
			return c.listResources(ctx, callerOf(req))
		case *mcp.ReadResourceRequest:
			return c.readResource(ctx, callerOf(req), req.Params.URI)
		default:
			return next(ctx, method, req)
		}
	}
}

func (c *client) listResources(ctx context.Context, from caller) (mcp.Result, error) {
	lease, err := c.lease(ctx, from)
	if err != nil {
		return nil, protocolError(jsonrpc.CodeInvalidRequest, err)
	}
	defer lease.Release()
	infos := lease.Registry.List()
	resources := make([]*mcp.Resource, len(infos))
	for i, info := range infos {
		resources[i] = &mcp.Resource{
			URI:         resourceScheme + info.Name + resourcePath,
			Name:        info.Name + resourceSuffix,
			Description: fmt.Sprintf("Schema overview of source %q (%s)", info.Name, info.Engine),
			MIMEType:    result.MediaType,
		}
	}
	return &mcp.ListResourcesResult{Resources: resources, CacheScope: privateCache}, nil
}

func (c *client) readResource(ctx context.Context, from caller, uri string) (mcp.Result, error) {
	rest, schemed := strings.CutPrefix(uri, resourceScheme)
	name, suffixed := strings.CutSuffix(rest, resourcePath)
	if !schemed || !suffixed {
		return nil, protocolError(jsonrpc.CodeInvalidParams,
			fmt.Errorf("unknown resource %q; expected %s<source>%s", uri, resourceScheme, resourcePath))
	}
	schema, err := c.run(ctx, from, operation{name, anySource, func(ctx context.Context, src source.Source, out *result.Encoder) error {
		return src.Schema(ctx, "", "", out)
	}})
	if rejected, ok := errors.AsType[rejection](err); ok {
		return nil, protocolError(rejected.code, err)
	}
	if err != nil {
		return nil, protocolError(jsonrpc.CodeInternalError, err)
	}
	return &mcp.ReadResourceResult{
		Contents:   []*mcp.ResourceContents{{URI: uri, MIMEType: result.MediaType, Text: schema}},
		CacheScope: privateCache,
	}, nil
}
