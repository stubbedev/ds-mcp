package dial

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/net/nettest"
)

func tunnelPair(t *testing.T) (near, far net.Conn) {
	t.Helper()
	b := passwordBastion(t)
	accepted, done := make(chan net.Conn), make(chan struct{})
	b.routes["peer.internal:1"] = startService(t, func(conn net.Conn) {
		accepted <- conn
		<-done
	})
	t.Cleanup(func() { close(done) })
	near = mustDial(t, trustingDialer(t, b, testTiming()), "peer.internal:1")
	return near, <-accepted
}

func TestTunnelConnBehavesLikeASocket(t *testing.T) {
	t.Parallel()
	nettest.TestConn(t, func() (net.Conn, net.Conn, func(), error) {
		near, far := tunnelPair(t)
		return near, far, func() {
			near.Close()
			far.Close()
		}, nil
	})
}

func TestTunnelConnKeepsDataAcrossADeadline(t *testing.T) {
	t.Parallel()
	near, far := tunnelPair(t)
	near.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	_, err := near.Read(make([]byte, 1))
	if timeout, ok := errors.AsType[net.Error](err); !ok || !timeout.Timeout() || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read past the deadline: %v", err)
	}
	const late = "late"
	io.WriteString(far, late)
	time.Sleep(50 * time.Millisecond)
	near.SetReadDeadline(time.Now().Add(waitLimit))
	got := make([]byte, len(late))
	if _, err := io.ReadFull(near, got); err != nil || string(got) != late {
		t.Fatalf("read %q, %v; want %q", got, err, late)
	}
}

func TestTunnelConnWriteDeadline(t *testing.T) {
	t.Parallel()
	near, _ := tunnelPair(t)
	near.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := io.Copy(near, neverEnding{}); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write to a peer that does not read: %v", err)
	}
}

func TestTunnelConnDeliversWhatWasWrittenBeforeClose(t *testing.T) {
	t.Parallel()
	near, far := tunnelPair(t)
	sent := bytes.Repeat([]byte("ds-mcp"), 1<<16)
	go func() {
		near.Write(sent)
		near.Close()
	}()
	got, err := io.ReadAll(far)
	if err != nil || !bytes.Equal(got, sent) {
		t.Fatalf("the peer got %d bytes, %v; want %d", len(got), err, len(sent))
	}
	if _, err := near.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Errorf("read after Close: %v, want %v", err, net.ErrClosed)
	}
}

func TestTunnelConnReadsUntilThePeerCloses(t *testing.T) {
	t.Parallel()
	near, far := tunnelPair(t)
	sent := bytes.Repeat([]byte("ds-mcp"), 1<<16)
	go func() {
		far.Write(sent)
		far.Close()
	}()
	got, err := io.ReadAll(near)
	if err != nil || !bytes.Equal(got, sent) {
		t.Fatalf("read %d bytes, %v; want %d", len(got), err, len(sent))
	}
}

func TestTunnelConnCloseGivesUpOnAPeerThatDoesNotRead(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	stalled := make(chan struct{})
	b.routes["deaf.internal:1"] = startService(t, func(net.Conn) { <-stalled })
	t.Cleanup(func() { close(stalled) })
	timing := testTiming()
	timing.flush, timing.idle = 50*time.Millisecond, 50*time.Millisecond
	d := trustingDialer(t, b, timing)
	conn := mustDial(t, d, "deaf.internal:1")
	conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	io.Copy(conn, neverEnding{})
	d.mu.Lock()
	s := d.current
	d.mu.Unlock()
	conn.Close()
	eventually(t, "the ssh connection is unused and closes", func() bool { return s.ctx.Err() != nil })
}
