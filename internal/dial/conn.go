package dial

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"syscall"
	"time"
)

type tunnelEnds struct {
	local  net.Addr
	remote net.Addr
}

// tunnelConn puts an in-memory pipe in front of an ssh channel, which has no
// deadlines.
type tunnelConn struct {
	net.Conn
	ends    tunnelEnds
	ssh     context.Context
	channel net.Conn
	flush   time.Duration
	closed  chan struct{}
	close   func() error
}

func newTunnelConn(ssh context.Context, channel net.Conn, ends tunnelEnds, flush time.Duration) (*tunnelConn, func()) {
	near, far := net.Pipe()
	c := &tunnelConn{Conn: near, ends: ends, ssh: ssh, channel: channel, flush: flush, closed: make(chan struct{})}
	c.close = sync.OnceValue(c.shutdown)
	return c, func() { c.copy(far) }
}

func (c *tunnelConn) copy(far net.Conn) {
	stop := context.AfterFunc(c.ssh, func() { _ = far.Close() })
	defer stop()
	var sending sync.WaitGroup
	sending.Go(func() {
		_, _ = io.Copy(c.channel, far)
		_ = c.channel.Close()
	})
	_, _ = io.Copy(far, c.channel)
	_ = far.Close()
	sending.Wait()
}

func (c *tunnelConn) LocalAddr() net.Addr { return c.ends.local }

func (c *tunnelConn) RemoteAddr() net.Addr { return c.ends.remote }

func (c *tunnelConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	return n, c.socketError("read", err, io.EOF)
}

func (c *tunnelConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	return n, c.socketError("write", err, syscall.EPIPE)
}

func (c *tunnelConn) Close() error { return c.close() }

// shutdown lets the last written bytes reach the server, but not forever: a
// server that stopped reading would otherwise hold the channel open.
func (c *tunnelConn) shutdown() error {
	close(c.closed)
	time.AfterFunc(c.flush, func() { _ = c.channel.Close() })
	return c.Conn.Close()
}

// socketError gives the errors of a TCP socket, which drivers know how to
// handle. A lost ssh connection must not look like the end of the data.
func (c *tunnelConn) socketError(op string, err, peerClosed error) error {
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		return err
	}
	select {
	case <-c.closed:
		return c.opError(op, net.ErrClosed)
	default:
	}
	if c.ssh.Err() != nil {
		return c.opError(op, syscall.ECONNRESET)
	}
	if errors.Is(peerClosed, io.EOF) {
		return io.EOF
	}
	return c.opError(op, peerClosed)
}

func (c *tunnelConn) opError(op string, err error) error {
	return &net.OpError{Op: op, Net: c.ends.remote.Network(), Source: c.ends.local, Addr: c.ends.remote, Err: err}
}
