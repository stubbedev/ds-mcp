package dial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/stubbedev/ds-mcp/internal/logattr"
)

const (
	keepaliveRequest = "keepalive@openssh.com"

	keepaliveInterval = 15 * time.Second
	// OpenSSH answers nothing while it resolves the name of a database host.
	keepaliveReply = 15 * time.Second
	idleLimit      = 5 * time.Minute
	flushLimit     = 5 * time.Second
)

var (
	errLost    = errors.New("the ssh connection was lost")
	errIdle    = errors.New("the ssh connection was idle")
	errNoReply = errors.New("no reply to a keepalive")
)

type timing struct {
	connect           time.Duration
	keepaliveInterval time.Duration
	keepaliveReply    time.Duration
	idle              time.Duration
	flush             time.Duration
}

func defaultTiming(connect time.Duration) timing {
	return timing{
		connect:           connect,
		keepaliveInterval: keepaliveInterval,
		keepaliveReply:    keepaliveReply,
		idle:              idleLimit,
		flush:             flushLimit,
	}
}

type sshDialer struct {
	server sshServer
	timing timing
	log    *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	tasks  sync.WaitGroup

	mu      sync.Mutex
	current *session
}

type session struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   *time.Timer
	users  int

	ready  chan struct{}
	client *ssh.Client
	err    error
}

func newSSHDialer(server sshServer, timing timing, log *slog.Logger) *sshDialer {
	ctx, cancel := context.WithCancel(context.Background())
	return &sshDialer{server: server, timing: timing, log: log, ctx: ctx, cancel: cancel}
}

func (d *sshDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	asked, err := parseTarget(network, address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, d.timing.connect)
	defer cancel()
	conn, err := d.dial(ctx, asked)
	if errors.Is(err, errLost) {
		return d.dial(ctx, asked)
	}
	return conn, err
}

func (d *sshDialer) Close() error {
	d.mu.Lock()
	d.cancel()
	d.mu.Unlock()
	d.tasks.Wait()
	return nil
}

func (d *sshDialer) dial(ctx context.Context, asked target) (net.Conn, error) {
	s, err := d.acquire(ctx)
	if err != nil {
		return nil, err
	}
	channel, err := s.client.DialContext(ctx, asked.network, asked.String())
	if err == nil {
		return d.forward(s, channel, asked)
	}
	defer d.release(s)
	if _, refused := errors.AsType[*ssh.OpenChannelError](err); refused || ctx.Err() != nil {
		return nil, d.reachError(asked, err)
	}
	s.cancel(err)
	return nil, d.reachError(asked, fmt.Errorf("%w: %w", errLost, err))
}

func (d *sshDialer) reachError(asked target, err error) error {
	return fmt.Errorf("reach %s through ssh server %s: %w", asked, d.server, err)
}

func (d *sshDialer) acquire(ctx context.Context) (*session, error) {
	s, err := d.join()
	if err != nil {
		return nil, err
	}
	select {
	case <-s.ready:
		err = s.err
	case <-ctx.Done():
		err = d.server.connectError(ctx.Err())
	}
	if err != nil {
		d.release(s)
		return nil, err
	}
	return s, nil
}

func (d *sshDialer) join() (*session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		return nil, d.server.connectError(net.ErrClosed)
	}
	if d.current == nil || d.current.ctx.Err() != nil {
		d.current = d.open()
	}
	d.current.users++
	d.current.idle.Stop()
	return d.current, nil
}

func (d *sshDialer) open() *session {
	s := &session{ready: make(chan struct{})}
	s.ctx, s.cancel = context.WithCancelCause(d.ctx)
	s.idle = time.AfterFunc(d.timing.idle, func() { d.expire(s) })
	d.tasks.Go(func() { d.serve(s) })
	return s
}

func (d *sshDialer) release(s *session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s.users--
	if s.users == 0 && s.ctx.Err() == nil {
		s.idle.Reset(d.timing.idle)
	}
}

func (d *sshDialer) expire(s *session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s.users == 0 {
		s.cancel(errIdle)
	}
}

func (d *sshDialer) serve(s *session) {
	defer s.idle.Stop()
	ctx, cancel := context.WithTimeout(d.ctx, d.timing.connect)
	client, err := d.server.connect(ctx, s.cancel)
	cancel()
	if err != nil {
		s.err = err
		s.cancel(err)
		close(s.ready)
		return
	}
	s.client = client
	close(s.ready)
	d.log.Debug("ssh connected", logServer, d.server.String())

	context.AfterFunc(s.ctx, func() { _ = client.Close() })
	d.tasks.Go(func() { d.keepAlive(s) })
	s.cancel(client.Wait())
	if cause := context.Cause(s.ctx); d.ctx.Err() == nil && !errors.Is(cause, errIdle) {
		d.log.Warn("ssh connection lost", logServer, d.server.String(), logattr.Error(cause))
	}
}

func (d *sshDialer) keepAlive(s *session) {
	ticker := time.NewTicker(d.timing.keepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
		overdue := time.AfterFunc(d.timing.keepaliveReply, func() { s.cancel(errNoReply) })
		_, _, err := s.client.SendRequest(keepaliveRequest, true, nil)
		overdue.Stop()
		if err != nil {
			s.cancel(fmt.Errorf("send a keepalive: %w", err))
			return
		}
	}
}

func (d *sshDialer) forward(s *session, channel net.Conn, asked target) (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		_ = channel.Close()
		return nil, d.server.connectError(net.ErrClosed)
	}
	conn, copyData := newTunnelConn(s.ctx, channel, tunnelEnds{local: s.client.LocalAddr(), remote: asked}, d.timing.flush)
	d.tasks.Go(func() {
		defer d.release(s)
		copyData()
	})
	return conn, nil
}
