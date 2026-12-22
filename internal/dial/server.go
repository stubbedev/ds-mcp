package dial

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"

	"golang.org/x/crypto/ssh"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const knownHostsName = "known_hosts"

type sshServer struct {
	address        string
	login          login
	knownHostsPath string
}

func newSSHServer(cfg config.SSH, env config.Environment, log *slog.Logger) (sshServer, error) {
	knownHostsPath := cfg.KnownHostsFile
	if knownHostsPath == "" && !cfg.InsecureIgnoreHostKey {
		dir, err := sshDirectory(env)
		if err != nil {
			return sshServer{}, fmt.Errorf("ssh needs `%s`: %w", config.FieldKnownHostsFile, err)
		}
		knownHostsPath = filepath.Join(dir, knownHostsName)
	}
	return sshServer{
		address:        hostPort(cfg.Host, cfg.Port),
		login:          login{cfg: cfg, env: env, log: log},
		knownHostsPath: knownHostsPath,
	}, nil
}

func (s sshServer) String() string { return s.login.cfg.User + "@" + s.address }

// connect logs in to the server. It calls lost before any user of the client can
// notice that the network connection broke.
func (s sshServer) connect(ctx context.Context, lost func(error)) (*ssh.Client, error) {
	client, err := s.handshake(ctx, lost)
	if err == nil {
		return client, nil
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return nil, s.connectError(err)
}

func (s sshServer) connectError(err error) error {
	return fmt.Errorf("connect to ssh server %s: %w", s, err)
}

func (s sshServer) handshake(ctx context.Context, lost func(error)) (*ssh.Client, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cfg, err := s.clientConfig(ctx)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	network, err := dialer.DialContext(ctx, NetworkTCP, s.address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = network.Close() })
	conn, channels, requests, err := ssh.NewClientConn(watchedConn{Conn: network, lost: lost}, s.address, cfg)
	if err != nil {
		stop()
		return nil, err
	}
	client := ssh.NewClient(conn, channels, requests)
	if !stop() {
		_ = client.Close()
		return nil, ctx.Err()
	}
	return client, nil
}

func (s sshServer) clientConfig(ctx context.Context) (*ssh.ClientConfig, error) {
	cfg := &ssh.ClientConfig{User: s.login.cfg.User, AuthCallback: s.login.callback(ctx)}
	if s.login.cfg.InsecureIgnoreHostKey {
		cfg.HostKeyCallback = ssh.InsecureIgnoreHostKey() //nolint:gosec // the user asked for it in the config
		return cfg, nil
	}
	hosts, err := readKnownHosts(s.knownHostsPath)
	if err != nil {
		return nil, err
	}
	cfg.HostKeyCallback = hosts.check
	cfg.HostKeyAlgorithms = hosts.algorithms(s.address)
	return cfg, nil
}

type watchedConn struct {
	net.Conn
	lost func(error)
}

func (c watchedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.lost(err)
	}
	return n, err
}
