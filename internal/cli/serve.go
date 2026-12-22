package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/engines"
	"github.com/stubbedev/ds-mcp/internal/registry"
	"github.com/stubbedev/ds-mcp/internal/server"
)

type transport string

const (
	transportStdio transport = "stdio"
	transportHTTP  transport = "http"
)

var transports = []string{string(transportStdio), string(transportHTTP)}

func (t *transport) String() string { return string(*t) }

func (*transport) Type() string { return strings.Join(transports, "|") }

func (t *transport) Set(value string) error {
	if !slices.Contains(transports, value) {
		return fmt.Errorf("must be one of %s", strings.Join(transports, ", "))
	}
	*t = transport(value)
	return nil
}

type serveOptions struct {
	config    string
	transport transport
	httpAddr  string
	readOnly  bool
}

func newServe(version string, log *slog.Logger) *cobra.Command {
	options := serveOptions{transport: transportStdio}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the MCP server",
		Args:  noArguments,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return options.serve(cmd, version, log)
		},
	}
	flags := cmd.Flags()
	flags.StringVarP(&options.config, "config", "c", "", "config `file`; by default "+config.AppName+
		"/config.json in ~/.config or in the platform's config directory. A "+config.DotenvFileName+" beside it supplies ${VAR} values")
	flags.VarP(&options.transport, "transport", "t", "how clients connect")
	flags.StringVar(&options.httpAddr, "http-addr", "", "listen `address`, instead of http.addr in the config")
	flags.BoolVar(&options.readOnly, "read-only", false, "make every source read-only, whatever the config says")
	return cmd
}

func (o serveOptions) serve(cmd *cobra.Command, version string, log *slog.Logger) (err error) {
	loader, err := config.NewLoader(config.ProcessEnvironment(), log, o.readOnly)
	if err != nil {
		return err
	}
	global, err := loader.LoadGlobal(o.config)
	if err != nil {
		return err
	}
	resolver := registry.NewResolver(global, loader, collectSooner(engines.Factory(log)), log)
	defer func() { err = errors.Join(err, resolver.Close()) }()
	mcpServer := server.New(resolver, version, log)
	if o.transport == transportHTTP {
		return mcpServer.ServeHTTP(cmd.Context(), o.http(global))
	}
	limitProcessors()
	return serveStdio(cmd.Context(), mcpServer, server.Streams{In: cmd.InOrStdin(), Out: cmd.OutOrStdout()})
}

func (o serveOptions) http(global *config.Config) config.HTTP {
	settings := config.DefaultHTTP()
	if global != nil {
		settings = global.HTTP
	}
	if o.httpAddr != "" {
		settings.Addr = o.httpAddr
	}
	return settings
}

func serveStdio(ctx context.Context, mcpServer *server.Server, streams server.Streams) error {
	workdir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("find the workspace: %w", err)
	}
	return mcpServer.ServeStdio(ctx, streams, workdir)
}
