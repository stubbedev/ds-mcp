package mssql

import (
	"context"
	"database/sql/driver"
	"net"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
)

type connector struct {
	config  msdsn.Config
	dialer  dial.Dialer
	timeout time.Duration
}

func newConnector(cfg config.Source, dialer dial.Dialer) (connector, error) {
	o, err := newOptions(cfg)
	if err != nil {
		return connector{}, err
	}
	driverConfig, err := o.driverConfig()
	if err != nil {
		return connector{}, err
	}
	return connector{config: driverConfig, dialer: dialer, timeout: cfg.ConnectTimeout()}, nil
}

func (c connector) Driver() driver.Driver { return new(mssqldb.Driver) }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	attempt := &loginDialer{Dialer: c.dialer, host: c.config.Host}
	base := mssqldb.NewConnectorConfig(c.config)
	base.Dialer = attempt
	conn, err := base.Connect(ctx)
	if !attempt.finish() && err == nil {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return conn, err
}

// loginDialer closes its connection when the context ends before the login is
// done, because the driver waits for the server without a deadline. Having a
// host name keeps the driver from resolving the name itself.
type loginDialer struct {
	dial.Dialer
	host    string
	release func() bool
}

func (d *loginDialer) HostName() string { return d.host }

func (d *loginDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	d.release = context.AfterFunc(ctx, func() { _ = conn.Close() })
	return conn, nil
}

func (d *loginDialer) finish() (inTime bool) { return d.release == nil || d.release() }
