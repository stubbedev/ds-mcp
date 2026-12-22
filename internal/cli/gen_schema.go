package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const schemaFileMode = 0o644

func newGenSchema() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "gen-schema",
		Short: "Write the config JSON Schema",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			schema, err := config.Schema()
			if err != nil {
				return err
			}
			if err := replaceFile(output, schema); err != nil {
				return fmt.Errorf("write the config schema: %w", err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s\n", output)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", config.SchemaFileName, "file to write")
	return cmd
}

func replaceFile(path string, content []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(tmp.Name()))
		}
	}()
	_, writeErr := tmp.Write(content)
	if err := errors.Join(writeErr, tmp.Chmod(schemaFileMode), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
