// Package cli is the ds-mcp command line.
package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	exitOK = iota
	exitFailure
	exitUsage
)

func Main(manifest []byte) int {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	version, err := versionFrom(manifest)
	if err != nil {
		log.Error(err.Error())
		return exitFailure
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal kills the process instead of waiting for running calls.
	context.AfterFunc(ctx, stop)
	err = newRoot(version, log).ExecuteContext(ctx)
	if err != nil {
		log.Error(err.Error())
	}
	return exitCode(err)
}

const versionFlag = "version"

var errNoCommand = errors.New("a command is required")

// usageError is a command line that cannot be run.
type usageError struct{ error }

func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	if _, isUsage := errors.AsType[usageError](err); isUsage {
		return exitUsage
	}
	return exitFailure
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

func newRoot(version string, log *slog.Logger) *cobra.Command {
	var showVersion bool
	root := &cobra.Command{
		Use:           config.AppName,
		Short:         "DataStore MCP: multi-engine data-source MCP server",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError{fmt.Errorf("unknown command %q; see %s --help", args[0], cmd.Name())}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if showVersion {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), config.AppName, version)
				return err
			}
			cmd.SetOut(cmd.ErrOrStderr())
			return usageError{errors.Join(errNoCommand, cmd.Help())}
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	// Not cobra's own version support: SetVersionTemplate links text/template, and with it every method of every dependency.
	root.Flags().BoolVarP(&showVersion, versionFlag, "V", false, "print the version")
	root.AddCommand(newServe(version, log), newGenSchema())
	return root
}

func noArguments(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return usageError{err}
	}
	return nil
}
