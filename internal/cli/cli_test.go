package cli

import (
	"bytes"
	"log/slog"
	"testing"
)

func TestVersionComesFromTheManifest(t *testing.T) {
	t.Parallel()

	version, err := versionFrom([]byte(`{"name":"x","version":"1.2.3"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root := newRoot(version, slog.New(slog.DiscardHandler))
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "ds-mcp 1.2.3\n"; got != want {
		t.Errorf("--version printed %q, want %q", got, want)
	}
}
