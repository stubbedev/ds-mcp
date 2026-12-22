// Package source defines what every database engine implements.
package source

import (
	"context"
	"encoding/json/jsontext"

	"github.com/stubbedev/ds-mcp/internal/result"
)

type Request struct {
	Query    jsontext.Value
	Database string
	Limit    int
}

type Source interface {
	Ping(ctx context.Context) error
	Query(ctx context.Context, req Request, out *result.Encoder) error
	Execute(ctx context.Context, req Request, out *result.Encoder) error
	Schema(ctx context.Context, database, table string, out *result.Encoder) error
	Close() error
}
