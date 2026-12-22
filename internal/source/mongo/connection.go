package mongo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
)

const (
	srvScheme = "mongodb+srv://"

	maxConnections    = 4
	idleTimeout       = time.Minute
	heartbeatInterval = time.Minute
	pollingMonitor    = "poll"
	closeTimeout      = 5 * time.Second
)

// connection opens the client on first use and keeps it.
type connection struct {
	cfg    config.Source
	dialer dial.Dialer
	client chan *mongo.Client
}

func newConnection(cfg config.Source, dialer dial.Dialer) *connection {
	c := &connection{cfg: cfg, dialer: dialer, client: make(chan *mongo.Client, 1)}
	c.client <- nil
	return c
}

func (c *connection) open(ctx context.Context) (*mongo.Client, error) {
	select {
	case <-ctx.Done():
		return nil, connectError(ctx.Err())
	case client := <-c.client:
		if client != nil {
			c.client <- client
			return client, nil
		}
	}
	type outcome struct {
		client *mongo.Client
		err    error
	}
	opened := make(chan outcome, 1)
	go func() {
		client, err := c.start()
		c.client <- client
		opened <- outcome{client, err}
	}()
	select {
	case <-ctx.Done():
		return nil, connectError(ctx.Err())
	case result := <-opened:
		return result.client, result.err
	}
}

// start may look up SRV records, which the driver does without a context.
func (c *connection) start() (*mongo.Client, error) {
	client, err := mongo.Connect(clientOptions(c.cfg, c.dialer))
	if err != nil {
		return nil, connectError(err)
	}
	return client, nil
}

func connectError(err error) error { return fmt.Errorf("connect to mongodb: %w", err) }

func (c *connection) close() error {
	client := <-c.client
	c.client <- nil
	if client == nil {
		return c.dialer.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	return errors.Join(client.Disconnect(ctx), c.dialer.Close())
}

func clientOptions(cfg config.Source, dialer dial.Dialer) *options.ClientOptions {
	opts := options.Client().
		SetMaxPoolSize(maxConnections).
		SetMaxConnIdleTime(idleTimeout).
		SetHeartbeatInterval(heartbeatInterval).
		SetServerMonitoringMode(pollingMonitor)
	if cfg.DSN != "" {
		opts.ApplyURI(cfg.DSN)
	} else {
		applyFields(opts, cfg)
	}
	opts.SetDialer(dialer).
		SetConnectTimeout(cfg.ConnectTimeout()).
		SetServerSelectionTimeout(cfg.ConnectTimeout())
	if reachesOneServer(cfg) {
		opts.SetHosts(opts.Hosts[:min(1, len(opts.Hosts))]).SetDirect(true)
	}
	return opts
}

func applyFields(opts *options.ClientOptions, cfg config.Source) {
	port := cmp.Or(cfg.Port, cfg.Engine.DefaultPort())
	opts.SetHosts([]string{net.JoinHostPort(cmp.Or(cfg.Host, config.DefaultHost), strconv.Itoa(int(port)))})
	if cfg.User != "" {
		opts.SetAuth(options.Credential{
			AuthSource:  cfg.Database,
			Username:    cfg.User,
			Password:    cfg.Password,
			PasswordSet: cfg.Password != "",
		})
	}
}

// The driver refuses a direct connection for an SRV name. Over SSH the servers
// behind the name can be reached; a container is one server.
func reachesOneServer(cfg config.Source) bool {
	return cfg.Docker != nil || cfg.SSH != nil && !strings.HasPrefix(cfg.DSN, srvScheme)
}
