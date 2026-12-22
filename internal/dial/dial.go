// Package dial opens network connections to a database directly, through an SSH
// server, or into a docker container.
package dial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	NetworkTCP  = "tcp"
	NetworkUnix = "unix"
)

const (
	logServer    = "server"
	logContainer = config.FieldContainer
	logAddress   = "address"
)

type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	Close() error
}

func New(cfg config.Source, log *slog.Logger) (Dialer, error) {
	if cfg.Docker != nil {
		return newContainerDialer(*cfg.Docker, cfg.ConnectTimeout(), runDocker, log), nil
	}
	if cfg.SSH != nil {
		server, err := newSSHServer(*cfg.SSH, config.ProcessEnvironment(), log)
		if err != nil {
			return nil, err
		}
		return newSSHDialer(server, defaultTiming(cfg.ConnectTimeout()), log), nil
	}
	return direct{timeout: cfg.ConnectTimeout()}, nil
}

type direct struct {
	timeout time.Duration
}

func (d direct) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, address)
}

func (direct) Close() error { return nil }

var errOnlyTCP = errors.New("only TCP works through ssh or docker")

// target is the address a driver asked for. Connections report it as their
// remote address, because drivers dial that address again to cancel a query.
type target struct {
	network string
	host    string
	port    uint16
}

func parseTarget(network, address string) (target, error) {
	switch network {
	case NetworkTCP, NetworkTCP + "4", NetworkTCP + "6":
	default:
		return target{}, targetError(network, address, errOnlyTCP)
	}
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return target{}, targetError(network, address, err)
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil {
		return target{}, targetError(network, address, err)
	}
	return target{network: network, host: host, port: uint16(port)}, nil
}

func targetError(network, address string, err error) error {
	return fmt.Errorf("dial %s %q: %w", network, address, err)
}

func (t target) Network() string { return t.network }

func (t target) String() string { return hostPort(t.host, t.port) }

func hostPort(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10))
}
