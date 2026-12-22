package dial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/logattr"
)

const (
	agentSocketVariable = "SSH_AUTH_SOCK"
	agentNetwork        = "unix"
	sshDirectoryName    = ".ssh"
)

var errNotSet = errors.New("not set")

var defaultKeyNames = []string{"id_ed25519", "id_rsa", "id_ecdsa"}

type login struct {
	cfg config.SSH
	env config.Environment
	log *slog.Logger
}

type loginStep struct {
	name  string
	offer func(ctx context.Context) (ssh.AuthMethod, error)
}

func (l login) steps() []loginStep {
	var steps []loginStep
	if l.cfg.IdentityFile != "" {
		steps = append(steps, loginStep{config.FieldIdentityFile, l.identity})
	}
	if l.cfg.UseAgent {
		steps = append(steps, loginStep{config.FieldUseAgent, l.agent})
	}
	if l.cfg.Password != "" {
		steps = append(steps, loginStep{config.FieldPassword, l.password})
	}
	if len(steps) > 0 {
		return steps
	}
	return []loginStep{
		{"ssh-agent", l.agentIfRunning},
		{"~/.ssh default keys", l.defaultKeys},
	}
}

func (l login) callback(ctx context.Context) ssh.ClientAuthCallback {
	steps := l.steps()
	tried := make([]string, 0, len(steps))
	return func(*ssh.ClientAuthContext) (ssh.AuthMethod, error) {
		for len(tried) < len(steps) {
			step := steps[len(tried)]
			tried = append(tried, step.name)
			method, err := step.offer(ctx)
			if method != nil || err != nil {
				return method, err
			}
		}
		return nil, fmt.Errorf("authentication as %s failed (tried: %s)", l.cfg.User, strings.Join(tried, ", "))
	}
}

func (l login) identity(context.Context) (ssh.AuthMethod, error) {
	key, err := loadKey(l.cfg.IdentityFile, l.cfg.Passphrase)
	if err != nil {
		return nil, err
	}
	return ssh.PublicKeys(key), nil
}

func (l login) password(context.Context) (ssh.AuthMethod, error) {
	return ssh.Password(l.cfg.Password), nil
}

func (l login) agent(ctx context.Context) (ssh.AuthMethod, error) {
	socket, _ := l.env.Lookup(agentSocketVariable)
	if socket == "" {
		return nil, agentError(errNotSet)
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, agentNetwork, socket)
	if err != nil {
		return nil, agentError(err)
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		return nil, fmt.Errorf("list the keys of the ssh-agent at %s: %w", socket, err)
	}
	return ssh.PublicKeys(signers...), nil
}

func agentError(err error) error {
	return fmt.Errorf("connect to the ssh-agent (%s): %w", agentSocketVariable, err)
}

func (l login) agentIfRunning(ctx context.Context) (ssh.AuthMethod, error) {
	method, err := l.agent(ctx)
	if err != nil {
		l.skip(err)
		return nil, nil
	}
	return method, nil
}

func (l login) skip(reason error) {
	l.log.Debug("skipping a default ssh login", logattr.Error(reason))
}

func (l login) defaultKeys(context.Context) (ssh.AuthMethod, error) {
	dir, err := sshDirectory(l.env)
	if err != nil {
		l.skip(err)
		return nil, nil
	}
	keys := make([]ssh.Signer, 0, len(defaultKeyNames))
	for _, name := range defaultKeyNames {
		key, err := loadKey(filepath.Join(dir, name), l.cfg.Passphrase)
		if err != nil {
			l.skip(err)
			continue
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return ssh.PublicKeys(keys...), nil
}

func sshDirectory(env config.Environment) (string, error) {
	home, err := env.HomeDir()
	if err != nil {
		return "", fmt.Errorf("find ~/.ssh: %w", err)
	}
	return filepath.Join(home, sshDirectoryName), nil
}

func loadKey(path, passphrase string) (ssh.Signer, error) {
	pem, err := os.ReadFile(path) //nolint:gosec // the user names the key file in the config
	if err != nil {
		return nil, fmt.Errorf("read ssh key: %w", err)
	}
	key, err := ssh.ParsePrivateKey(pem)
	if _, encrypted := errors.AsType[*ssh.PassphraseMissingError](err); encrypted && passphrase != "" {
		key, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
	}
	if err != nil {
		return nil, fmt.Errorf("load ssh key %s: %w", path, err)
	}
	return key, nil
}
