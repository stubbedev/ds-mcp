package rest

import (
	"fmt"
	"net/http"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/web"
)

const (
	headerAuthorization = "Authorization"

	portHTTP  = 80
	portHTTPS = 443
)

type endpoint struct {
	origin string
	prefix string
	header http.Header
}

func newEndpoint(cfg config.Source) (endpoint, error) {
	server, err := web.NewEndpoint(cfg, web.Ports{HTTP: portHTTP, HTTPS: portHTTPS})
	if err != nil {
		return endpoint{}, err
	}
	if server.Query != "" {
		return endpoint{}, fmt.Errorf("%s dsn takes no parameters", cfg.Engine)
	}
	prefix, err := parsePath(server.Path)
	if err != nil {
		return endpoint{}, fmt.Errorf("parse the path of the %s dsn: %w", cfg.Engine, err)
	}
	e := endpoint{origin: server.Origin, header: credentials(cfg, server)}
	if len(prefix) > 0 {
		e.prefix = encodePath(prefix)
	}
	return e, nil
}

func credentials(cfg config.Source, server web.Endpoint) http.Header {
	carrier := http.Request{Header: http.Header{}}
	switch {
	case cfg.APIKey != "":
		d := dialects[cfg.Engine]
		carrier.Header.Set(d.keyHeader, d.keyPrefix+cfg.APIKey)
	case server.User != "" || server.Password != "":
		carrier.SetBasicAuth(server.User, server.Password)
	}
	return carrier.Header
}
