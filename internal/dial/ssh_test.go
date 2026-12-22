package dial

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestSSHLogin(t *testing.T) {
	t.Parallel()
	accepted, other := newPrivateKey(t), newPrivateKey(t)
	tests := map[string]struct {
		auth      func(*ssh.ServerConfig)
		configure func(t *testing.T, cfg *config.SSH, home string)
		agentKeys []ed25519.PrivateKey
		wantErr   []string
	}{
		"password": {
			auth:      passwordOnly,
			configure: func(_ *testing.T, cfg *config.SSH, _ string) { cfg.Password = testPassword },
		},
		"wrong password": {
			auth:      passwordOnly,
			configure: func(_ *testing.T, cfg *config.SSH, _ string) { cfg.Password = "secret-guess" },
			wantErr:   []string{"authentication as deploy failed (tried: password)"},
		},
		"identity file": {
			auth: acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(t *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = writeKey(t, filepath.Join(home, "key"), accepted, "")
			},
		},
		"identity file with a passphrase": {
			auth: acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(t *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = writeKey(t, filepath.Join(home, "key"), accepted, "sesame")
				cfg.Passphrase = "sesame"
			},
		},
		"passphrase for a key that is not encrypted": {
			auth: acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(t *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = writeKey(t, filepath.Join(home, "key"), accepted, "")
				cfg.Passphrase = "sesame"
			},
		},
		"missing passphrase": {
			auth: passwordOnly,
			configure: func(t *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = writeKey(t, filepath.Join(home, "key"), accepted, "sesame")
				cfg.Password = testPassword
			},
			wantErr: []string{"load ssh key", "passphrase"},
		},
		"missing identity file": {
			auth: passwordOnly,
			configure: func(_ *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = filepath.Join(home, "absent")
				cfg.Password = testPassword
			},
			wantErr: []string{"read ssh key", "absent"},
		},
		"agent": {
			auth:      acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(_ *testing.T, cfg *config.SSH, _ string) { cfg.UseAgent = true },
			agentKeys: []ed25519.PrivateKey{other, accepted},
		},
		"agent after a refused identity file": {
			auth: acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(t *testing.T, cfg *config.SSH, home string) {
				cfg.IdentityFile = writeKey(t, filepath.Join(home, "key"), other, "")
				cfg.UseAgent = true
			},
			agentKeys: []ed25519.PrivateKey{accepted},
		},
		"password after a refused agent": {
			auth: passwordOnly,
			configure: func(_ *testing.T, cfg *config.SSH, _ string) {
				cfg.UseAgent = true
				cfg.Password = testPassword
			},
			agentKeys: []ed25519.PrivateKey{other},
		},
		"requested agent is not running": {
			auth: passwordOnly,
			configure: func(_ *testing.T, cfg *config.SSH, _ string) {
				cfg.UseAgent = true
				cfg.Password = testPassword
			},
			wantErr: []string{"SSH_AUTH_SOCK", "not set"},
		},
		"nothing configured uses the agent": {
			auth:      acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(*testing.T, *config.SSH, string) {},
			agentKeys: []ed25519.PrivateKey{accepted},
		},
		"nothing configured falls back to a default key": {
			auth: acceptKey(signerOf(t, accepted).PublicKey()),
			configure: func(t *testing.T, _ *config.SSH, home string) {
				writeKey(t, filepath.Join(home, ".ssh", "id_ed25519"), other, "sesame")
				writeKey(t, filepath.Join(home, ".ssh", "id_ecdsa"), accepted, "")
			},
			agentKeys: []ed25519.PrivateKey{other},
		},
		"nothing configured and nothing found": {
			auth:      passwordOnly,
			configure: func(*testing.T, *config.SSH, string) {},
			wantErr:   []string{"tried: ssh-agent, ~/.ssh default keys"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hostKey := signerOf(t, newPrivateKey(t))
			b := startBastion(t, hostKey, tt.auth)
			b.routes[databaseAddr] = startService(t, echo)
			home := t.TempDir()
			writeKnownHosts(t, filepath.Join(home, ".ssh", "known_hosts"), b.address, hostKey.PublicKey())
			cfg := sshConfigFor(t, b.address)
			tt.configure(t, &cfg, home)
			var socket string
			if tt.agentKeys != nil {
				socket = startAgent(t, tt.agentKeys...)
			}
			d := dialerFor(t, cfg, environmentWith(home, socket), testTiming())

			conn, err := d.DialContext(t.Context(), "tcp", databaseAddr)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				requireEcho(t, conn)
				return
			}
			requireError(t, err, tt.wantErr...)
			if cfg.Password != "" && strings.Contains(err.Error(), cfg.Password) {
				t.Errorf("error %q contains the password", err)
			}
		})
	}
}

func requireError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestSSHRefusesHostKeys(t *testing.T) {
	t.Parallel()
	recorded := signerOf(t, newPrivateKey(t)).PublicKey()
	tests := map[string]struct {
		record func(t *testing.T, path, address string)
		want   []string
	}{
		"no known_hosts file": {
			record: func(*testing.T, string, string) {},
			want:   []string{"is unknown", "ssh-keyscan"},
		},
		"another host is recorded": {
			record: func(t *testing.T, path, _ string) { writeKnownHosts(t, path, "elsewhere:22", recorded) },
			want:   []string{"is unknown"},
		},
		"changed key": {
			record: func(t *testing.T, path, address string) { writeKnownHosts(t, path, address, recorded) },
			want:   []string{"has CHANGED", ssh.FingerprintSHA256(recorded), "line 1"},
		},
		"changed key type": {
			record: func(t *testing.T, path, address string) {
				writeKnownHosts(t, path, address, signerOf(t, newECDSA(t)).PublicKey())
			},
			want: []string{"has CHANGED", ssh.KeyAlgoECDSA256},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hostKey := signerOf(t, newPrivateKey(t))
			b := startBastion(t, hostKey, passwordOnly)
			cfg := sshConfigFor(t, b.address)
			cfg.Password = testPassword
			cfg.KnownHostsFile = filepath.Join(t.TempDir(), "hosts")
			tt.record(t, cfg.KnownHostsFile, b.address)
			d := dialerFor(t, cfg, environmentWith(t.TempDir(), ""), testTiming())

			_, err := d.DialContext(t.Context(), "tcp", databaseAddr)
			requireError(t, err, append(tt.want, b.address, ssh.FingerprintSHA256(hostKey.PublicKey()))...)
			if n := b.handshakes.Load(); n != 0 {
				t.Errorf("logged in %d times", n)
			}
		})
	}
}

func TestSSHAcceptsAHostKeyAddedLater(t *testing.T) {
	t.Parallel()
	hostKey := signerOf(t, newPrivateKey(t))
	b := startBastion(t, hostKey, passwordOnly)
	b.routes[databaseAddr] = startService(t, echo)
	home := t.TempDir()
	cfg := sshConfigFor(t, b.address)
	cfg.Password = testPassword
	d := dialerFor(t, cfg, environmentWith(home, ""), testTiming())
	if _, err := d.DialContext(t.Context(), "tcp", databaseAddr); err == nil {
		t.Fatal("dialed through an unknown host")
	}
	writeKnownHosts(t, filepath.Join(home, ".ssh", "known_hosts"), b.address, hostKey.PublicKey())
	requireEcho(t, mustDial(t, d, databaseAddr))
}

func TestSSHPicksTheRecordedHostKey(t *testing.T) {
	t.Parallel()
	recorded := signerOf(t, newECDSA(t))
	b := &bastion{address: "127.0.0.1:0", config: &ssh.ServerConfig{}, routes: map[string]string{}}
	b.config.AddHostKey(signerOf(t, newPrivateKey(t)))
	b.config.AddHostKey(recorded)
	passwordOnly(b.config)
	b.start(t)
	t.Cleanup(b.stop)
	b.routes[databaseAddr] = startService(t, echo)
	cfg := sshConfigFor(t, b.address)
	cfg.Password = testPassword
	cfg.KnownHostsFile = writeKnownHosts(t, filepath.Join(t.TempDir(), "hosts"), b.address, recorded.PublicKey())
	requireEcho(t, mustDial(t, dialerFor(t, cfg, environmentWith("", ""), testTiming()), databaseAddr))
}

func TestSSHSharesOneConnection(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	d := trustingDialer(t, b, testTiming())
	if n := b.handshakes.Load(); n != 0 {
		t.Fatalf("connected %d times before the first dial", n)
	}
	var dials sync.WaitGroup
	for range 20 {
		dials.Go(func() {
			conn, err := d.DialContext(t.Context(), "tcp", databaseAddr)
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		})
	}
	dials.Wait()
	if n := b.handshakes.Load(); n != 1 {
		t.Errorf("made %d ssh connections, want 1", n)
	}
}

func TestSSHReportsTheOriginalAddress(t *testing.T) {
	t.Parallel()
	conn := mustDial(t, trustingDialer(t, passwordBastion(t), testTiming()), databaseAddr)
	if got := conn.RemoteAddr(); got.Network() != "tcp" || got.String() != databaseAddr {
		t.Errorf("remote address is %s %s, want tcp %s", got.Network(), got, databaseAddr)
	}
}

func TestSSHUnreachableTargetKeepsTheConnection(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	d := trustingDialer(t, b, testTiming())
	open := mustDial(t, d, databaseAddr)
	_, err := d.DialContext(t.Context(), "tcp", "nowhere.internal:1")
	requireError(t, err, "nowhere.internal:1", b.address, "no such host")
	requireEcho(t, open)
	if n := b.handshakes.Load(); n != 1 {
		t.Errorf("made %d ssh connections, want 1", n)
	}
}

func TestSSHRejectsOtherNetworks(t *testing.T) {
	t.Parallel()
	d := trustingDialer(t, passwordBastion(t), testTiming())
	for _, tt := range []struct{ network, address string }{
		{"unix", "/run/db.sock"}, {"tcp", "no-port"}, {"tcp", "db:postgres"},
	} {
		if _, err := d.DialContext(t.Context(), tt.network, tt.address); err == nil {
			t.Errorf("dialed %s %s", tt.network, tt.address)
		}
	}
}

func TestSSHReconnectsAfterARestart(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	d := trustingDialer(t, b, testTiming())
	old := mustDial(t, d, databaseAddr)
	requireEcho(t, old)

	b.stop()
	old.SetDeadline(time.Now().Add(waitLimit))
	if _, err := old.Read(make([]byte, 1)); !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("read from a lost connection: %v, want %v", err, syscall.ECONNRESET)
	}
	if _, err := d.DialContext(t.Context(), "tcp", databaseAddr); err == nil {
		t.Fatal("dialed through a stopped server")
	}

	b.start(t)
	requireEcho(t, mustDial(t, d, databaseAddr))
	if n := b.handshakes.Load(); n != 2 {
		t.Errorf("made %d ssh connections, want 2", n)
	}
}

func TestSSHDialSurvivesALostConnection(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	d := trustingDialer(t, b, testTiming())
	for range 20 {
		mustDial(t, d, databaseAddr).Close()
		b.disconnect()
		mustDial(t, d, databaseAddr).Close()
	}
}

func TestSSHDropsASilentServer(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	timing := testTiming()
	timing.keepaliveInterval, timing.keepaliveReply = 20*time.Millisecond, 200*time.Millisecond
	d := trustingDialer(t, b, timing)
	conn := mustDial(t, d, databaseAddr)
	time.Sleep(2 * timing.keepaliveReply)
	requireEcho(t, conn)

	b.silent.Store(true)
	conn.SetDeadline(time.Now().Add(waitLimit))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("read: %v, want %v", err, syscall.ECONNRESET)
	}
	b.silent.Store(false)
	requireEcho(t, mustDial(t, d, databaseAddr))
	if n := b.handshakes.Load(); n != 2 {
		t.Errorf("made %d ssh connections, want 2", n)
	}
}

func TestSSHClosesWhenIdle(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	timing := testTiming()
	timing.idle = 50 * time.Millisecond
	d := trustingDialer(t, b, timing)
	conn := mustDial(t, d, databaseAddr)
	time.Sleep(4 * timing.idle)
	requireEcho(t, conn)
	d.mu.Lock()
	first := d.current
	d.mu.Unlock()

	conn.Close()
	eventually(t, "the idle connection closes", func() bool { return first.ctx.Err() != nil })
	if cause := context.Cause(first.ctx); !errors.Is(cause, errIdle) {
		t.Errorf("closed because of %v, want %v", cause, errIdle)
	}
	requireEcho(t, mustDial(t, d, databaseAddr))
	if n := b.handshakes.Load(); n != 2 {
		t.Errorf("made %d ssh connections, want 2", n)
	}
}

func unresponsiveServer(t *testing.T) string {
	t.Helper()
	return startService(t, func(conn net.Conn) { io.Copy(io.Discard, conn) })
}

func TestSSHHandshakeIsBounded(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		connect time.Duration
		ctx     time.Duration
	}{
		"by the connect timeout": {connect: 50 * time.Millisecond, ctx: time.Minute},
		"by the context":         {connect: time.Minute, ctx: 50 * time.Millisecond},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := sshConfigFor(t, unresponsiveServer(t))
			cfg.InsecureIgnoreHostKey = true
			d := dialerFor(t, cfg, environmentWith("", ""), defaultTiming(tt.connect))
			ctx, cancel := context.WithTimeout(t.Context(), tt.ctx)
			defer cancel()
			start := time.Now()
			_, err := d.DialContext(ctx, "tcp", databaseAddr)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error is %v, want %v", err, context.DeadlineExceeded)
			}
			if took := time.Since(start); took > waitLimit/2 {
				t.Errorf("took %s", took)
			}
		})
	}
}

func TestSSHCancelledDialDoesNotFailTheOthers(t *testing.T) {
	t.Parallel()
	b := passwordBastion(t)
	d := trustingDialer(t, b, testTiming())
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.DialContext(cancelled, "tcp", databaseAddr); !errors.Is(err, context.Canceled) {
		t.Fatalf("error is %v, want %v", err, context.Canceled)
	}
	requireEcho(t, mustDial(t, d, databaseAddr))
	if n := b.handshakes.Load(); n != 1 {
		t.Errorf("made %d ssh connections, want 1", n)
	}
}

func TestSSHVerifiesTLSAgainstTheOriginalHost(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host)
	}))
	defer server.Close()
	b := passwordBastion(t)
	b.routes["example.com:443"] = server.Listener.Addr().String()
	b.routes["wrong.test:443"] = server.Listener.Addr().String()
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = trustingDialer(t, b, testTiming()).DialContext
	transport.DialTLSContext = nil
	client := &http.Client{Transport: transport}
	defer client.CloseIdleConnections()

	response, err := client.Get("https://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "example.com" {
		t.Errorf("got %q, %v", body, err)
	}
	if response, err := client.Get("https://wrong.test/"); err == nil {
		response.Body.Close()
		t.Error("accepted a certificate for another host")
	}
}

func TestSSHCloseLeavesNoGoroutines(t *testing.T) {
	b := passwordBastion(t)
	b.routes["flood.internal:1"] = startService(t, func(conn net.Conn) {
		for {
			if _, err := conn.Write(make([]byte, 32<<10)); err != nil {
				return
			}
		}
	})
	b.routes["deaf.internal:1"] = startService(t, func(conn net.Conn) { conn.Read(make([]byte, 1)); time.Sleep(time.Second) })
	d := trustingDialer(t, b, testTiming())
	requireEcho(t, mustDial(t, d, databaseAddr))
	mustDial(t, d, "flood.internal:1")
	deaf := mustDial(t, d, "deaf.internal:1")
	deaf.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	io.Copy(deaf, neverEnding{})
	mustDial(t, d, databaseAddr).Close()

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DialContext(t.Context(), "tcp", databaseAddr); !errors.Is(err, net.ErrClosed) {
		t.Errorf("dial after Close: %v, want %v", err, net.ErrClosed)
	}
	b.stop()
	requireNoTunnelGoroutines(t)
}

func TestSSHCloseDuringTheHandshakeLeavesNoGoroutines(t *testing.T) {
	cfg := sshConfigFor(t, unresponsiveServer(t))
	cfg.InsecureIgnoreHostKey = true
	d := dialerFor(t, cfg, environmentWith("", ""), defaultTiming(time.Minute))
	failed := make(chan error, 1)
	go func() {
		_, err := d.DialContext(t.Context(), "tcp", databaseAddr)
		failed <- err
	}()
	time.Sleep(50 * time.Millisecond)
	d.Close()
	if err := <-failed; err == nil {
		t.Error("dialed through a server that never answered")
	}
	requireNoTunnelGoroutines(t)
}

type neverEnding struct{}

func (neverEnding) Read(p []byte) (int, error) { return len(p), nil }

func requireNoTunnelGoroutines(t *testing.T) {
	t.Helper()
	var left []string
	for deadline := time.Now().Add(waitLimit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		left = nil
		stacks := make([]byte, 4<<20)
		for stack := range bytes.SplitSeq(stacks[:runtime.Stack(stacks, true)], []byte("\n\n")) {
			for _, owner := range []string{"crypto/ssh.", "(*sshDialer)", "(*tunnelConn)"} {
				if bytes.Contains(stack, []byte(owner)) {
					left = append(left, string(stack))
					break
				}
			}
		}
		if len(left) == 0 {
			return
		}
	}
	t.Fatalf("%d goroutines are left:\n%s", len(left), strings.Join(left, "\n\n"))
}
