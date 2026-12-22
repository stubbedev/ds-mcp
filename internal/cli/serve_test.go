package cli

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestExitCodes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		"no command":        {nil, exitUsage, "", "Usage:"},
		"unknown command":   {[]string{"nope"}, exitUsage, "", ""},
		"unknown flag":      {[]string{"serve", "--nope"}, exitUsage, "", ""},
		"unknown transport": {[]string{"serve", "-t", "HTTP"}, exitUsage, "", ""},
		"extra argument":    {[]string{"serve", "extra"}, exitUsage, "", ""},
		"missing config":    {[]string{"serve", "-c", filepath.Join(t.TempDir(), "missing.json")}, exitFailure, "", ""},
		"short version":     {[]string{"-V"}, exitOK, "ds-mcp 1.2.3\n", ""},
		"help":              {[]string{"serve", "--help"}, exitOK, "--http-addr", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			root := newRoot("1.2.3", slog.New(slog.DiscardHandler))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(append([]string{}, tc.args...))
			err := root.Execute()
			if got := exitCode(err); got != tc.code {
				t.Errorf("exit code %d for %v, want %d", got, err, tc.code)
			}
			if !strings.Contains(stdout.String(), tc.stdout) || tc.stdout == "" && stdout.Len() > 0 {
				t.Errorf("stdout is %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("stderr is %q", stderr.String())
			}
		})
	}
	if got := exitCode(errors.New("x")); got != exitFailure {
		t.Errorf("a plain error exits with %d", got)
	}
}

func TestServeAnswersOnStandardOutput(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"sources":{"db":{"engine":"mongodb"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	root := newRoot("1.2.3", slog.New(slog.DiscardHandler))
	root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"))
	root.SetOut(&stdout)
	root.SetArgs([]string{"serve", "--config", path, "--read-only"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(stdout.String()) {
		if !strings.HasPrefix(line, `{"jsonrpc"`) {
			t.Errorf("stdout has %q", line)
		}
	}
}

func TestHTTPSettings(t *testing.T) {
	t.Parallel()
	configured := &config.Config{HTTP: config.HTTP{Addr: "127.0.0.1:1", Path: "/x"}}
	for name, tc := range map[string]struct {
		options    serveOptions
		global     *config.Config
		addr, path string
	}{
		"defaults":                   {serveOptions{}, nil, "127.0.0.1:7100", "/mcp"},
		"the config":                 {serveOptions{}, configured, "127.0.0.1:1", "/x"},
		"--http-addr":                {serveOptions{httpAddr: ":2"}, configured, ":2", "/x"},
		"--http-addr without config": {serveOptions{httpAddr: ":2"}, nil, ":2", "/mcp"},
	} {
		if got := tc.options.http(tc.global); got.Addr != tc.addr || got.Path != tc.path {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
