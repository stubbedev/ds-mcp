package redis

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	driver "github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"

	"github.com/stubbedev/ds-mcp/internal/dial"
)

const (
	maxBusyLinks = 32
	maxIdleLinks = 8
	idleTimeout  = 5 * time.Minute

	noTimeout     = -1
	noRetries     = -1
	noPipelines   = -1
	resp3         = 3
	singleAttempt = 1
)

var errConnectionLost = errors.New("connection to the server was lost")

// pool hands every call a connection of its own. go-redis pools cannot: they never expose
// which socket a call runs on, so a cancelled call could not be stopped.
type pool struct {
	endpoint       endpoint
	dialer         dial.Dialer
	connectTimeout time.Duration
	busy           chan struct{}

	mu     sync.Mutex
	idle   []*link
	closed bool
}

type link struct {
	client      *driver.Client
	conn        net.Conn
	database    int
	established bool
	expiry      *time.Timer
}

func newPool(e endpoint, dialer dial.Dialer, connectTimeout time.Duration) *pool {
	return &pool{endpoint: e, dialer: dialer, connectTimeout: connectTimeout, busy: make(chan struct{}, maxBusyLinks)}
}

func (p *pool) run(ctx context.Context, database int, cmd command, reply io.Writer) error {
	select {
	case p.busy <- struct{}{}:
		defer func() { <-p.busy }()
	case <-ctx.Done():
		return fmt.Errorf("wait for one of %d busy redis connections: %w", maxBusyLinks, context.Cause(ctx))
	}
	l, err := p.take(ctx, database)
	if err != nil {
		return fmt.Errorf("connect to redis at %s, database %d: %w", p.endpoint.address, database, err)
	}
	if err := l.run(ctx, cmd, reply); err != nil {
		l.close()
		return fmt.Errorf("send %s to redis: %w", cmd[0], err)
	}
	p.put(l)
	return nil
}

func (p *pool) take(ctx context.Context, database int) (*link, error) {
	ctx, cancel := context.WithTimeout(ctx, p.connectTimeout)
	defer cancel()
	if l := p.takeIdle(database); l != nil {
		if l.check(ctx) == nil {
			return l, nil
		}
		l.close()
		p.closeIdle()
	}
	return p.open(ctx, database)
}

func (p *pool) takeIdle(database int) *link {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, l := range slices.Backward(p.idle) {
		if l.database == database {
			p.idle = slices.Delete(p.idle, i, i+1)
			l.expiry.Stop()
			return l
		}
	}
	return nil
}

func (p *pool) put(l *link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		l.close()
		return
	}
	if len(p.idle) == maxIdleLinks {
		p.idle[0].expiry.Stop()
		p.idle[0].close()
		p.idle = slices.Delete(p.idle, 0, 1)
	}
	l.expiry = time.AfterFunc(idleTimeout, func() { p.expire(l) })
	p.idle = append(p.idle, l)
}

func (p *pool) expire(l *link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i := slices.Index(p.idle, l); i >= 0 {
		p.idle = slices.Delete(p.idle, i, i+1)
		l.close()
	}
}

func (p *pool) closeIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.idle {
		l.expiry.Stop()
		l.close()
	}
	p.idle = nil
}

func (p *pool) close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.closeIdle()
	return p.dialer.Close()
}

func (p *pool) open(ctx context.Context, database int) (*link, error) {
	conn, err := p.dialer.DialContext(ctx, dial.NetworkTCP, p.endpoint.address)
	if err != nil {
		return nil, err
	}
	l := newLink(conn, p.endpoint, database)
	if err := l.check(ctx); err != nil {
		l.close()
		return nil, err
	}
	return l, nil
}

func newLink(conn net.Conn, e endpoint, database int) *link {
	l := &link{conn: conn, database: database}
	stream := conn
	if e.tls != nil {
		stream = tls.Client(conn, e.tls)
	}
	unused := make(chan net.Conn, 1)
	unused <- stream
	l.client = driver.NewClient(&driver.Options{
		Addr: e.address,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			select {
			case stream := <-unused:
				return stream, nil
			default:
				return nil, errConnectionLost
			}
		},
		OnConnect: func(context.Context, *driver.Conn) error {
			l.established = true
			return nil
		},
		Protocol:                 resp3,
		Username:                 e.user,
		Password:                 e.password,
		AuthEmptyPassword:        true,
		DB:                       database,
		MaxRetries:               noRetries,
		DialerRetries:            singleAttempt,
		ReadTimeout:              noTimeout,
		WriteTimeout:             noTimeout,
		ContextTimeoutEnabled:    true,
		PoolSize:                 1,
		PipelinePoolSize:         noPipelines,
		DisableIdentity:          true,
		MaintNotificationsConfig: &maintnotifications.Config{Mode: maintnotifications.ModeDisabled},
	})
	return l
}

// check accepts an error reply once the handshake is done: a user may lack permission for PING.
func (l *link) check(ctx context.Context) error {
	err := l.untilDone(ctx, func() error { return l.client.Ping(ctx).Err() })
	if _, answered := errors.AsType[driver.Error](err); answered && l.established {
		return nil
	}
	return err
}

func (l *link) run(ctx context.Context, cmd command, reply io.Writer) error {
	args := make([]any, len(cmd))
	for i, arg := range cmd {
		args[i] = arg
	}
	return l.untilDone(ctx, func() error { return l.client.DoRawWriteTo(ctx, reply, args...).Err() })
}

func (l *link) untilDone(ctx context.Context, exchange func() error) error {
	keep := context.AfterFunc(ctx, func() { _ = l.conn.Close() })
	err := exchange()
	if !keep() {
		return context.Cause(ctx)
	}
	return err
}

func (l *link) close() {
	_ = l.conn.Close()
	_ = l.client.Close()
}
