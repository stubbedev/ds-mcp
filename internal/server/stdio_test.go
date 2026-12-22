package server

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
)

const handshake = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"0"}}}` + "\n"

func TestStdioServesTheWorkspaceAndEndsWithItsInput(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	in, client := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- f.ServeStdio(t.Context(), Streams{In: in, Out: out}, workspaceWith(t, "db")) }()
	fmt.Fprintf(client, handshake+queryMessage+"\n", "limit", "")
	eventually(t, "answering", func() bool { return strings.Contains(out.String(), `"text":"1000"`) })
	fmt.Fprintf(client, queryMessage+"\n", "wait", "")
	receive(t, f.source.started, "starting the query")
	client.Close()
	receive(t, f.source.stopped, "cancelling the query")
	if err := receive(t, done, "ending"); err != nil {
		t.Error(err)
	}
	for line := range strings.Lines(out.String()) {
		if !strings.HasPrefix(line, `{"jsonrpc":"2.0"`) {
			t.Errorf("the output has more than protocol messages: %s", line)
		}
	}
}

func TestStdioEndsWhenInterrupted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSource())
	in, client := io.Pipe()
	defer client.Close()
	ctx, interrupt := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.ServeStdio(ctx, Streams{In: in, Out: io.Discard}, t.TempDir()) }()
	fmt.Fprintf(client, handshake+queryMessage+"\n", "wait", "")
	receive(t, f.source.started, "starting the query")
	interrupt()
	receive(t, f.source.stopped, "cancelling the query")
	if err := receive(t, done, "ending"); err != nil {
		t.Error(err)
	}
}
