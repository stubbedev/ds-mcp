// Package cli is the ds-mcp command line.
package cli

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func Main(manifest []byte) int {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	version, err := versionFrom(manifest)
	if err != nil {
		slog.Error(err.Error())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRoot(version).ExecuteContext(ctx); err != nil {
		slog.Error(err.Error())
		return 1
	}
	return 0
}

func versionFrom(manifest []byte) (string, error) {
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifest, &pkg); err != nil {
		return "", fmt.Errorf("read the version from package.json: %w", err)
	}
	return pkg.Version, nil
}

func newRoot(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           config.AppName,
		Short:         "DataStore MCP: multi-engine data-source MCP server",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("{{.Name}} {{.Version}}\n")
	root.AddCommand(newGenSchema())
	return root
}
