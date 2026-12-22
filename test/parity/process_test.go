//go:build parity

package parity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	envPrefix = "DS_MCP_"

	commandServe       = "serve"
	commandGenSchema   = "gen-schema"
	flagConfig         = "--config"
	flagConfigShort    = "-c"
	flagTransport      = "--transport"
	flagTransportShort = "-t"
	flagHTTPAddr       = "--http-addr"
	flagReadOnly       = "--read-only"
	flagVersion        = "--version"
	flagHelp           = "--help"
	flagOutput         = "--output"
	flagOutputShort    = "-o"
	envHome            = "HOME"
	envConfigHome      = "XDG_CONFIG_HOME"
	envDockerHost      = "DOCKER_HOST"
	envPath            = "PATH"
	envRustLog         = "RUST_LOG"
	configFile         = "config.json"
	schemaFile         = "config.schema.json"
	configDir          = "ds-mcp"
	envEngine          = envPrefix + "ENGINE"
	envSourceName      = envPrefix + "SOURCE_NAME"
	envDSN             = envPrefix + "DSN"
	envDatabasePath    = envPrefix + "PATH"
	envHost            = envPrefix + "HOST"
	envPort            = envPrefix + "PORT"
	envDatabase        = envPrefix + "DATABASE"
	envReadonly        = envPrefix + "READONLY"
	envSSHHost         = envPrefix + "SSH_HOST"
	envSSHUser         = envPrefix + "SSH_USER"
	envPII             = envPrefix + "PII"
	envPIIColumns      = envPrefix + "PII_COLUMNS"
	envPIIValues       = envPrefix + "PII_VALUES"
	envPIIMode         = envPrefix + "PII_MODE"
	envConfig          = envPrefix + "CONFIG"
	envSources         = envPrefix + "SOURCES"
	envReadOnly        = envPrefix + "READ_ONLY"
	envQueryTimeout    = envPrefix + "QUERY_TIMEOUT_SECONDS"

	transportHTTP = "http"
)

const (
	workspaceConfig = ".ds-mcp.json"
	exitDeadline    = 20 * time.Second
	maxLine         = 64 << 20
)

type launch struct {
	args []string
	env  map[string]string
	dir  string
}

func slot(n int, variable string) string {
	return fmt.Sprintf("%s%d_%s", envPrefix, n, strings.TrimPrefix(variable, envPrefix))
}

func serve(args ...string) launch { return launch{args: append([]string{commandServe}, args...)} }

func (l launch) in(dir string) launch {
	l.dir = dir
	return l
}

func (l launch) withEnv(env map[string]string) launch {
	l.env = env
	return l
}

// command gives the server an empty home and none of the caller's DS_MCP_* variables.
func (l launch) command(t *testing.T, ctx context.Context) (*exec.Cmd, *output) {
	t.Helper()
	cmd := exec.CommandContext(ctx, subject.binary, l.args...)
	cmd.Dir = l.dir
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	env := map[string]string{envPath: os.Getenv(envPath), envHome: t.TempDir(), envRustLog: "warn"}
	if host, set := os.LookupEnv(envDockerHost); set {
		env[envDockerHost] = host
	}
	maps.Copy(env, l.env)
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	stderr := &output{}
	cmd.Stderr = stderr
	return cmd, stderr
}

type output struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func (o *output) logOnFailure(t *testing.T) {
	if t.Failed() {
		t.Logf("server log:\n%.4000s", o)
	}
}

type exit struct {
	code           int
	stdout, stderr string
}

func runToExit(t *testing.T, l launch) exit {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), exitDeadline)
	defer cancel()
	cmd, stderr := l.command(t, ctx)
	stdout, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("%q did not exit within %s", l.args, exitDeadline)
	}
	if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited {
		t.Fatalf("run %q: %v", l.args, err)
	}
	return exit{code: cmd.ProcessState.ExitCode(), stdout: string(stdout), stderr: stderr.String()}
}

type stdio struct {
	client *workspace
	stdin  io.WriteCloser
	lines  *bufio.Scanner
	kill   func() error
}

func startStdio(t *testing.T, l launch, client *workspace) *session {
	t.Helper()
	cmd, stderr := l.command(t, context.Background())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, maxLine)
	t.Cleanup(func() {
		defer stderr.logOnFailure(t)
		stdin.Close()
		timer := time.AfterFunc(exitDeadline, func() { cmd.Process.Kill() })
		defer timer.Stop()
		if err := cmd.Wait(); err != nil {
			t.Errorf("the server did not exit cleanly after its input closed: %v", err)
		}
	})
	s := &session{transport: &stdio{client: client, stdin: stdin, lines: lines, kill: cmd.Process.Kill}}
	if err := s.initialize(client); err != nil {
		t.Fatal(err)
	}
	return s
}

func (c *stdio) notify(m outgoing) error {
	line, err := encode(m)
	if err != nil {
		return err
	}
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write to the server: %w", err)
	}
	return nil
}

func (c *stdio) roundTrip(request outgoing) (incoming, error) {
	timer := time.AfterFunc(requestDeadline, func() { c.kill() })
	defer timer.Stop()
	if err := c.notify(request); err != nil {
		return incoming{}, err
	}
	for c.lines.Scan() {
		var m incoming
		if err := json.Unmarshal(c.lines.Bytes(), &m); err != nil {
			return incoming{}, fmt.Errorf("decode the stdout line %.200q: %w", c.lines.Text(), err)
		}
		if m.answers(request) {
			return m, nil
		}
		if !m.isRequest() {
			continue
		}
		answer, err := c.client.answer(m)
		if err != nil {
			return incoming{}, err
		}
		if err := c.notify(answer); err != nil {
			return incoming{}, err
		}
	}
	return incoming{}, fmt.Errorf("the server closed its output or gave no answer within %s: %w", requestDeadline, errors.Join(c.lines.Err(), io.ErrUnexpectedEOF))
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeJSON(t *testing.T, path string, v any) string {
	t.Helper()
	text, err := encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, path, string(text))
}

func writeConfig(t *testing.T, config object) string {
	t.Helper()
	return writeJSON(t, filepath.Join(t.TempDir(), configFile), config)
}

func sources(named object) object { return object{"sources": named} }

func startConfigured(t *testing.T, config object, args ...string) *session {
	t.Helper()
	return startStdio(t, serve(append(args, flagConfig, writeConfig(t, config))...), nil)
}
