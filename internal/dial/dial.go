// Package dial opens network connections to a database directly, through an SSH
// server, or into a docker container.
package dial

import (
	"context"
	"net"
)

type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	Close() error
}
