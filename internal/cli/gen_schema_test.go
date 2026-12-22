package cli

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestGenSchemaReplacesTheOutputFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	root := newRoot("1.2.3", slog.New(slog.DiscardHandler))
	root.SetErr(&stderr)
	root.SetArgs([]string{"gen-schema", "-o", path})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	want, err := config.Schema()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("wrote %q", got)
	}
	if stderr.String() != "wrote "+path+"\n" {
		t.Errorf("stderr = %q", stderr.String())
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("left %v behind (%v)", entries, err)
	}
}

func TestGenSchemaReportsAnUnwritableOutput(t *testing.T) {
	t.Parallel()
	root := newRoot("1.2.3", slog.New(slog.DiscardHandler))
	root.SetArgs([]string{"gen-schema", "--output", filepath.Join(t.TempDir(), "missing", "schema.json")})
	if err := root.Execute(); err == nil {
		t.Error("wrote into a missing directory")
	}
}
