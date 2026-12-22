package server

import (
	"context"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Streams struct {
	In  io.Reader
	Out io.Writer
}

// ServeStdio serves one client until its input ends or ctx is done, and then
// cancels the calls still running. The client started this process inside its
// workspace, so workdir and its parents are searched for a workspace config.
func (s *Server) ServeStdio(ctx context.Context, streams Streams, workdir string) error {
	server := s.newSession(withParents(workdir))
	session, err := server.Connect(ctx, &mcp.IOTransport{
		Reader:        endWith(ctx, streams.In),
		Writer:        unclosable{streams.Out},
		MaxLineLength: maxMessageBytes,
	}, nil)
	if err == nil {
		err = session.Wait()
	}
	if err != nil {
		return fmt.Errorf("serve over stdio: %w", err)
	}
	return nil
}

// endWith ends the input when ctx is done, because a blocked read of stdin cannot be interrupted.
func endWith(ctx context.Context, in io.Reader) io.ReadCloser {
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = writer.Close() })
	go func() {
		defer stop()
		_, err := io.Copy(writer, in)
		_ = writer.CloseWithError(err)
	}()
	return reader
}

type unclosable struct{ io.Writer }

func (unclosable) Close() error { return nil }
