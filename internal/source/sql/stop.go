package sql

import (
	"log/slog"
	"time"

	"github.com/stubbedev/ds-mcp/internal/logattr"
)

// StopTimeout bounds the request that stops an abandoned statement on the server.
const StopTimeout = 10 * time.Second

func WarnNotStopped(log *slog.Logger, err error) {
	log.Warn("could not stop a cancelled statement on the server", logattr.Error(err))
}
