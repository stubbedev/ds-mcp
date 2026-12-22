//go:build integration

package dial

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"golang.org/x/crypto/ssh"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	sshdMemory   = 64 << 20
	sshdDeadline = 50 * time.Second
	sshdPort     = "2222"
	secondPort   = "7000"
	greeting     = "hello from the second service"
)

const sshdImage = `FROM redis:7-alpine
RUN apk add --no-cache openssh-server && adduser -D deploy && echo deploy:` + testPassword + ` | chpasswd
COPY authorized_keys /etc/ssh/authorized_keys
COPY host_key /etc/ssh/host_key
COPY sshd_config /etc/ssh/sshd_config
RUN chmod 600 /etc/ssh/host_key
CMD ["sh", "-c", "(while true; do echo '` + greeting + `' | nc -l -p ` + secondPort + `; done) & exec /usr/sbin/sshd -D -e"]
`

const sshdConfig = `Port ` + sshdPort + `
HostKey /etc/ssh/host_key
AuthorizedKeysFile /etc/ssh/authorized_keys
StrictModes no
AllowTcpForwarding yes
PasswordAuthentication yes
`

type sshd struct {
	container testcontainers.Container
	hostKey   ssh.PublicKey
	userKey   ed25519.PrivateKey
	address   string
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func startSSHD(t *testing.T) sshd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sshdDeadline)
	defer cancel()
	hostKey, userKey := newPrivateKey(t), newPrivateKey(t)
	dir := t.TempDir()
	writeKey(t, filepath.Join(dir, "host_key"), hostKey, "")
	writeFile(t, filepath.Join(dir, "authorized_keys"), ssh.MarshalAuthorizedKey(signerOf(t, userKey).PublicKey()))
	writeFile(t, filepath.Join(dir, "sshd_config"), []byte(sshdConfig))
	writeFile(t, filepath.Join(dir, "Dockerfile"), []byte(sshdImage))
	if err := os.Chmod(filepath.Join(dir, "authorized_keys"), 0o644); err != nil {
		t.Fatal(err)
	}
	address := freePort(t)
	_, hostPort, _ := strings.Cut(address, ":")
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Started:      true,
		Context:      dir,
		ExposedPorts: []string{sshdPort + "/tcp"},
		HostConfigModifier: func(host *container.HostConfig) {
			host.PortBindings = network.PortMap{network.MustParsePort(sshdPort + "/tcp"): {{HostIP: loopback, HostPort: hostPort}}}
			host.Memory, host.MemorySwap = sshdMemory, sshdMemory
		},
		WaitingFor: wait.ForLog("Server listening on"),
	})
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start sshd: %v", err)
	}
	return sshd{container: c, hostKey: signerOf(t, hostKey).PublicKey(), userKey: userKey, address: address}
}

func (s sshd) sourceConfig(t *testing.T) config.SSH {
	cfg := sshConfigFor(t, s.address)
	cfg.KnownHostsFile = writeKnownHosts(t, filepath.Join(t.TempDir(), "known_hosts"), s.address, s.hostKey)
	return cfg
}

func requireBanner(t *testing.T, d Dialer) {
	t.Helper()
	conn := mustDial(t, d, "localhost:"+sshdPort)
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(waitLimit))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "SSH-2.0-OpenSSH") {
		t.Fatalf("read %q, %v; want the ssh banner", line, err)
	}
}

func TestOpenSSH(t *testing.T) {
	server := startSSHD(t)
	withPassword := func(t *testing.T) config.SSH {
		cfg := server.sourceConfig(t)
		cfg.Password = testPassword
		return cfg
	}

	t.Run("login", func(t *testing.T) {
		tests := map[string]struct {
			configure func(t *testing.T, cfg *config.SSH)
			agent     bool
		}{
			"password": {configure: func(_ *testing.T, cfg *config.SSH) { cfg.Password = testPassword }},
			"key": {configure: func(t *testing.T, cfg *config.SSH) {
				cfg.IdentityFile = writeKey(t, filepath.Join(t.TempDir(), "id"), server.userKey, "sesame")
				cfg.Passphrase = "sesame"
			}},
			"agent":   {configure: func(_ *testing.T, cfg *config.SSH) { cfg.UseAgent = true }, agent: true},
			"default": {configure: func(*testing.T, *config.SSH) {}, agent: true},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				cfg := server.sourceConfig(t)
				tt.configure(t, &cfg)
				var socket string
				if tt.agent {
					socket = startAgent(t, newPrivateKey(t), server.userKey)
				}
				requireBanner(t, dialerFor(t, cfg, environmentWith(t.TempDir(), socket), testTiming()))
			})
		}
	})

	t.Run("host keys", func(t *testing.T) {
		cfg := withPassword(t)
		env := environmentWith(t.TempDir(), "")
		cfg.KnownHostsFile = filepath.Join(t.TempDir(), "absent")
		_, err := dialerFor(t, cfg, env, testTiming()).DialContext(t.Context(), "tcp", databaseAddr)
		requireError(t, err, "is unknown", server.address, ssh.FingerprintSHA256(server.hostKey))

		writeKnownHosts(t, cfg.KnownHostsFile, server.address, signerOf(t, newPrivateKey(t)).PublicKey())
		_, err = dialerFor(t, cfg, env, testTiming()).DialContext(t.Context(), "tcp", databaseAddr)
		requireError(t, err, "has CHANGED", server.address, ssh.FingerprintSHA256(server.hostKey))
	})

	t.Run("second service without a listening port", func(t *testing.T) {
		d := dialerFor(t, withPassword(t), environmentWith(t.TempDir(), ""), testTiming())
		requireBanner(t, d)
		conn := mustDial(t, d, "localhost:"+secondPort)
		conn.SetDeadline(time.Now().Add(waitLimit))
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil || strings.TrimSpace(line) != greeting {
			t.Fatalf("read %q, %v; want %q", line, err, greeting)
		}
		if own := ownListeners(t); len(own) != 0 {
			t.Errorf("the process listens on %q", own)
		}
	})

	t.Run("server restart", func(t *testing.T) {
		d := dialerFor(t, withPassword(t), environmentWith(t.TempDir(), ""), testTiming())
		requireBanner(t, d)
		stopTimeout := time.Second
		if err := server.container.Stop(t.Context(), &stopTimeout); err != nil {
			t.Fatal(err)
		}
		if _, err := d.DialContext(t.Context(), "tcp", "localhost:"+sshdPort); err == nil {
			t.Fatal("dialed through a stopped server")
		}
		if err := server.container.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		requireBanner(t, d)
	})

	t.Run("docker", func(t *testing.T) {
		d := newContainerDialer(config.Docker{Container: server.container.GetContainerID()}, waitLimit, runDocker, discard)
		requireBanner(t, d)
		conn := mustDial(t, d, "localhost:"+secondPort)
		if got := conn.(containerConn).TCPConn.RemoteAddr().String(); strings.HasPrefix(got, "127.") {
			t.Errorf("reached an unpublished port at %s, want the container IP", got)
		}
	})
}

func TestOwnListenersFindsAListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if own := ownListeners(t); len(own) != 1 {
		t.Errorf("found %q, want one listener", own)
	}
}

func ownListeners(t *testing.T) []string {
	t.Helper()
	const (
		stateField, inodeField = 3, 9
		listening              = "0A"
	)
	sockets := map[string]bool{}
	descriptors, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, descriptor := range descriptors {
		if link, err := os.Readlink("/proc/self/fd/" + descriptor.Name()); err == nil {
			sockets[link] = true
		}
	}
	var own []string
	for _, table := range []string{"tcp", "tcp6"} {
		content, err := os.ReadFile("/proc/self/net/" + table)
		if err != nil {
			t.Fatal(err)
		}
		for line := range bytes.Lines(content) {
			fields := strings.Fields(string(line))
			if fields[stateField] == listening && sockets[fmt.Sprintf("socket:[%s]", fields[inodeField])] {
				own = append(own, fields[1])
			}
		}
	}
	return own
}
