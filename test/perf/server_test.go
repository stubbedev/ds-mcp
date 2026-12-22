//go:build perf && linux && amd64

package perf

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/ds-mcp/test/perf/resident"
)

const (
	binaryVar = "DS_MCP_PERF_BINARY"
	protocol  = "2025-11-25"
	tracer    = "strace"
)

var subject string

func TestMain(m *testing.M) {
	binary, err := binaryUnderTest()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	subject = binary
	os.Exit(m.Run())
}

func binaryUnderTest() (string, error) {
	path := os.Getenv(binaryVar)
	if path == "" {
		return "", fmt.Errorf("%s must name the ds-mcp binary to measure", binaryVar)
	}
	binary, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s=%q: %w", binaryVar, path, err)
	}
	if _, err := os.Stat(binary); err != nil {
		return "", fmt.Errorf("find the binary named by %s: %w", binaryVar, err)
	}
	return binary, nil
}

type launch struct {
	binary string
	before []string
	config string
}

// command gives the server an empty home and nothing else of the caller's environment.
func (l launch) command(t *testing.T) *exec.Cmd {
	t.Helper()
	line := append(l.before, l.binary, "serve")
	if l.config != "" {
		line = append(line, "--config", l.config)
	}
	cmd := exec.CommandContext(t.Context(), line[0], line[1:]...)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + t.TempDir()}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of %q:\n%.4000s", cmd.Args, stderr)
		}
	})
	return cmd
}

type server struct {
	session *mcp.ClientSession
	process *os.Process
}

// start returns once the server has answered its first request.
func start(t *testing.T, l launch) *server {
	t.Helper()
	cmd := l.command(t)
	client := mcp.NewClient(&mcp.Implementation{Name: "perf", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatalf("start %q: %v", cmd.Args, err)
	}
	return &server{session: session, process: cmd.Process}
}

func (s *server) stop(t *testing.T) {
	t.Helper()
	if err := s.session.Close(); err != nil {
		t.Fatalf("stop the server: %v", err)
	}
}

func (s *server) listTools(t *testing.T) {
	t.Helper()
	if _, err := s.session.ListTools(t.Context(), nil); err != nil {
		t.Fatalf("list the tools: %v", err)
	}
}

func (s *server) call(t *testing.T, c call) {
	t.Helper()
	answer, err := s.session.CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.arguments})
	if err != nil {
		t.Fatalf("call %s: %v", c.tool, err)
	}
	if answer.IsError {
		text, _ := answer.Content[0].(*mcp.TextContent)
		t.Fatalf("%s failed: %s", c.tool, text.Text)
	}
}

func (s *server) memory(t *testing.T) resident.Memory {
	t.Helper()
	held, err := resident.Of(s.process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

type syscalls int

func (n syscalls) String() string { return strconv.Itoa(int(n)) + " system calls" }

func countSyscalls(t *testing.T) syscalls {
	t.Helper()
	path, err := exec.LookPath(tracer)
	if err != nil {
		t.Fatalf("find %s, which the dev shell provides: %v", tracer, err)
	}
	summary := filepath.Join(t.TempDir(), "summary")
	start(t, launch{binary: subject, before: []string{
		path, "--follow-forks", "--summary-only", "--summary-columns=calls,name", "--output=" + summary,
	}}).stop(t)
	text, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(text)) {
		calls, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name != "total" {
			continue
		}
		total, err := strconv.Atoi(calls)
		if err != nil {
			t.Fatalf("parse %q of %s: %v", line, tracer, err)
		}
		return syscalls(total)
	}
	t.Fatalf("%s wrote no total:\n%s", tracer, text)
	return 0
}
