//go:build blackbox

package blackbox

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// listener accepts on a loopback port and remembers every connection, so a test can count or cut them.
type listener struct {
	net.Listener
	accepted atomic.Int64
	mu       sync.Mutex
	open     []net.Conn
}

func listen(t *testing.T, serve func(net.Conn)) *listener {
	t.Helper()
	inner, err := net.Listen(networkTCP, anyLoopbackPort)
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{Listener: inner}
	var handlers sync.WaitGroup
	handlers.Go(func() {
		for {
			conn, err := inner.Accept()
			if err != nil {
				return
			}
			l.accepted.Add(1)
			l.mu.Lock()
			l.open = append(l.open, conn)
			l.mu.Unlock()
			handlers.Go(func() {
				defer conn.Close()
				serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		inner.Close()
		l.cut()
		handlers.Wait()
	})
	return l
}

func (l *listener) port() int { return l.Addr().(*net.TCPAddr).Port }

func (l *listener) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, conn := range l.open {
		conn.Close()
	}
	l.open = nil
}

// startTrap stands in for a database server that hangs up on everyone and counts who tried.
func startTrap(t *testing.T) *listener {
	t.Helper()
	return listen(t, func(net.Conn) {})
}

func startProxy(t *testing.T, target string) *listener {
	t.Helper()
	return listen(t, func(client net.Conn) {
		server, err := net.DialTimeout(networkTCP, target, startDeadline)
		if err != nil {
			t.Errorf("proxy to %s: %v", target, err)
			return
		}
		pipe(client, server)
	})
}

func pipe(a, b io.ReadWriteCloser) {
	var done sync.WaitGroup
	for _, way := range [][2]io.ReadWriteCloser{{a, b}, {b, a}} {
		done.Go(func() {
			io.Copy(way[0], way[1])
			way[0].Close()
		})
	}
	done.Wait()
}

const (
	networkTCP      = "tcp"
	loopback        = "127.0.0.1"
	anyLoopbackPort = loopback + ":0"
)

const (
	sshUser     = "tunnel"
	sshPassword = "p@ss:w/rd"
)

type sshServer struct {
	*listener
	hostKey   ssh.PublicKey
	clientKey ed25519.PrivateKey
}

func startSSH(t *testing.T) sshServer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	_, clientKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.NewSignerFromKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() != sshUser || string(password) != sshPassword {
				return nil, errors.New("wrong user or password")
			}
			return nil, nil
		},
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != sshUser || !bytes.Equal(key.Marshal(), client.PublicKey().Marshal()) {
				return nil, errors.New("wrong user or key")
			}
			return nil, nil
		},
	}
	config.AddHostKey(signer)
	return sshServer{
		listener:  listen(t, func(conn net.Conn) { serveSSH(conn, config) }),
		hostKey:   signer.PublicKey(),
		clientKey: clientKey,
	}
}

func serveSSH(conn net.Conn, config *ssh.ServerConfig) {
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for offered := range channels {
		if offered.ChannelType() != "direct-tcpip" {
			offered.Reject(ssh.UnknownChannelType, "only direct-tcpip")
			continue
		}
		go forward(offered)
	}
}

func forward(offered ssh.NewChannel) {
	var to struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(offered.ExtraData(), &to); err != nil {
		offered.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	target, err := net.DialTimeout(networkTCP, net.JoinHostPort(to.Host, strconv.FormatUint(uint64(to.Port), 10)), startDeadline)
	if err != nil {
		offered.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	channel, requests, err := offered.Accept()
	if err != nil {
		target.Close()
		return
	}
	go ssh.DiscardRequests(requests)
	pipe(channel, target)
}

type seenRequest struct {
	method, path, query, body string
	header                    http.Header
}

// stub answers for an HTTP engine and records what it was asked.
type stub struct {
	*httptest.Server
	mu   sync.Mutex
	seen []seenRequest
}

func startStub(t *testing.T, answer http.HandlerFunc) *stub {
	t.Helper()
	s := &stub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("stub: read the request: %v", err)
		}
		s.mu.Lock()
		s.seen = append(s.seen, seenRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Clone()})
		s.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) host() string { return s.Listener.Addr().String() }

func (s *stub) last() (seenRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) == 0 {
		return seenRequest{}, errors.New("the stub server received no request")
	}
	return s.seen[len(s.seen)-1], nil
}

func answering(contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, contentType)
		io.WriteString(w, body)
	}
}

func hang(patience time.Duration) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(patience):
		}
	}
}
