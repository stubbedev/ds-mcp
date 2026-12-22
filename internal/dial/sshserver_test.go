package dial

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skeema/knownhosts"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	testUser     = "deploy"
	testPassword = "hunter2"
	databaseHost = "db.internal"
	databaseAddr = databaseHost + ":5432"
	waitLimit    = 10 * time.Second
)

var discard = slog.New(slog.DiscardHandler)

func testTiming() timing { return defaultTiming(waitLimit) }

type bastion struct {
	address  string
	config   *ssh.ServerConfig
	routes   map[string]string
	listener net.Listener

	handshakes atomic.Int32
	silent     atomic.Bool

	mu    sync.Mutex
	conns []net.Conn
	tasks sync.WaitGroup
}

func passwordOnly(config *ssh.ServerConfig) {
	config.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() == testUser && string(password) == testPassword {
			return nil, nil
		}
		return nil, io.ErrUnexpectedEOF
	}
}

func acceptKey(key ssh.PublicKey) func(*ssh.ServerConfig) {
	return func(config *ssh.ServerConfig) {
		config.PublicKeyCallback = func(_ ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
			if string(offered.Marshal()) == string(key.Marshal()) {
				return nil, nil
			}
			return nil, io.ErrUnexpectedEOF
		}
	}
}

func startBastion(t *testing.T, hostKey ssh.Signer, auth func(*ssh.ServerConfig)) *bastion {
	t.Helper()
	b := &bastion{address: "127.0.0.1:0", config: &ssh.ServerConfig{}, routes: map[string]string{}}
	b.config.AddHostKey(hostKey)
	auth(b.config)
	b.start(t)
	t.Cleanup(b.stop)
	return b
}

func (b *bastion) start(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("tcp", b.address)
	if err != nil {
		t.Fatal(err)
	}
	b.listener, b.address = listener, listener.Addr().String()
	b.tasks.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			b.conns = append(b.conns, conn)
			b.mu.Unlock()
			b.tasks.Go(func() { b.serve(conn) })
		}
	})
}

func (b *bastion) disconnect() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, conn := range b.conns {
		conn.Close()
	}
	b.conns = nil
}

func (b *bastion) stop() {
	b.listener.Close()
	b.disconnect()
	b.tasks.Wait()
}

func (b *bastion) serve(network net.Conn) {
	defer network.Close()
	conn, channels, requests, err := ssh.NewServerConn(network, b.config)
	if err != nil {
		return
	}
	defer conn.Close()
	b.handshakes.Add(1)
	b.tasks.Go(func() {
		for request := range requests {
			if request.WantReply && !b.silent.Load() {
				request.Reply(false, nil)
			}
		}
	})
	for channel := range channels {
		b.tasks.Go(func() { b.proxy(channel) })
	}
}

func (b *bastion) proxy(incoming ssh.NewChannel) {
	var wanted struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(incoming.ExtraData(), &wanted); err != nil {
		incoming.Reject(ssh.UnknownChannelType, err.Error())
		return
	}
	route, ok := b.routes[hostPort(wanted.Host, uint16(wanted.Port))]
	if !ok {
		incoming.Reject(ssh.ConnectionFailed, "no such host")
		return
	}
	service, err := net.Dial("tcp", route)
	if err != nil {
		incoming.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	channel, requests, err := incoming.Accept()
	if err != nil {
		service.Close()
		return
	}
	b.tasks.Go(func() { ssh.DiscardRequests(requests) })
	b.tasks.Go(func() {
		io.Copy(channel, service)
		channel.Close()
		service.Close()
	})
	io.Copy(service, channel)
	service.Close()
}

func startService(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var tasks sync.WaitGroup
	tasks.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			tasks.Go(func() {
				defer conn.Close()
				handle(conn)
			})
		}
	})
	t.Cleanup(func() {
		listener.Close()
		tasks.Wait()
	})
	return listener.Addr().String()
}

func echo(conn net.Conn) { io.Copy(conn, conn) }

func newPrivateKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newECDSA(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signerOf(t *testing.T, key any) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func writeFile(t *testing.T, path string, content []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeKey(t *testing.T, path string, key ed25519.PrivateKey, passphrase string) string {
	t.Helper()
	var block *pem.Block
	var err error
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(key, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, path, pem.EncodeToMemory(block))
}

func writeKnownHosts(t *testing.T, path, address string, key ssh.PublicKey) string {
	t.Helper()
	return writeFile(t, path, []byte(knownhosts.Line([]string{address}, key)+"\n"))
}

func startAgent(t *testing.T, keys ...ed25519.PrivateKey) string {
	t.Helper()
	keyring := agent.NewKeyring()
	for _, key := range keys {
		if err := keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("", "agent") //nolint:usetesting // a socket path has a length limit that the directory of a test can exceed
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var tasks sync.WaitGroup
	tasks.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			tasks.Go(func() {
				defer conn.Close()
				agent.ServeAgent(keyring, conn)
			})
		}
	})
	t.Cleanup(func() {
		listener.Close()
		tasks.Wait()
	})
	return socket
}

func environmentWith(home, agentSocket string) config.Environment {
	return config.Environment{
		Lookup: func(name string) (string, bool) {
			if name == agentSocketVariable && agentSocket != "" {
				return agentSocket, true
			}
			return "", false
		},
		HomeDir: func() (string, error) { return home, nil },
	}
}

func sshConfigFor(t *testing.T, address string) config.SSH {
	t.Helper()
	at, err := parseTarget("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	return config.SSH{Host: at.host, Port: at.port, User: testUser}
}

func dialerFor(t *testing.T, cfg config.SSH, env config.Environment, timing timing) *sshDialer {
	t.Helper()
	server, err := newSSHServer(cfg, env, discard)
	if err != nil {
		t.Fatal(err)
	}
	d := newSSHDialer(server, timing, discard)
	t.Cleanup(func() { d.Close() })
	return d
}

func trustingDialer(t *testing.T, b *bastion, timing timing) *sshDialer {
	t.Helper()
	cfg := sshConfigFor(t, b.address)
	cfg.Password = testPassword
	cfg.InsecureIgnoreHostKey = true
	return dialerFor(t, cfg, environmentWith(t.TempDir(), ""), timing)
}

func passwordBastion(t *testing.T) *bastion {
	t.Helper()
	b := startBastion(t, signerOf(t, newPrivateKey(t)), passwordOnly)
	b.routes[databaseAddr] = startService(t, echo)
	return b
}

func mustDial(t *testing.T, d Dialer, address string) net.Conn {
	t.Helper()
	conn, err := d.DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatalf("dial %s: %v", address, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func requireEcho(t *testing.T, conn net.Conn) {
	t.Helper()
	const message = "ping"
	conn.SetDeadline(time.Now().Add(waitLimit))
	if _, err := io.WriteString(conn, message); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(message))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != message {
		t.Fatalf("read %q, want %q", got, message)
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(waitLimit); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}
