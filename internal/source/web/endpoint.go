// Package web holds what the engines that speak HTTP have in common.
package web

import (
	"cmp"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// Ports are used when a DSN names none.
type Ports struct{ HTTP, HTTPS uint16 }

func (p Ports) of(scheme string) (port uint16, known bool) {
	switch scheme {
	case schemeHTTP:
		return p.HTTP, true
	case schemeHTTPS:
		return p.HTTPS, true
	default:
		return 0, false
	}
}

type Endpoint struct {
	Origin   string
	User     string
	Password string
	// Path is percent-encoded.
	Path string
	// Query is as written in the DSN.
	Query string
}

func NewEndpoint(cfg config.Source, defaults Ports) (Endpoint, error) {
	dsn := &url.URL{Scheme: schemeHTTP}
	port := cfg.Engine.DefaultPort()
	if cfg.DSN != "" {
		var err error
		if dsn, port, err = parseDSN(cfg, defaults); err != nil {
			return Endpoint{}, err
		}
	}
	host := cmp.Or(cfg.Host, dsn.Hostname(), config.DefaultHost)
	origin := url.URL{Scheme: dsn.Scheme, Host: net.JoinHostPort(host, strconv.Itoa(int(cmp.Or(cfg.Port, port))))}
	password, _ := dsn.User.Password()
	return Endpoint{
		Origin:   origin.String(),
		User:     cmp.Or(cfg.User, dsn.User.Username()),
		Password: cmp.Or(cfg.Password, password),
		Path:     dsn.EscapedPath(),
		Query:    dsn.RawQuery,
	}, nil
}

func parseDSN(cfg config.Source, defaults Ports) (*url.URL, uint16, error) {
	parsed, err := url.Parse(cfg.DSN)
	if err != nil {
		// The parser's error quotes the DSN, password included.
		return nil, 0, fmt.Errorf("parse %s dsn: not a valid URL; percent-encode special characters in the user and password", cfg.Engine)
	}
	port, known := defaults.of(parsed.Scheme)
	if !known {
		return nil, 0, fmt.Errorf("%s dsn has scheme %q; use %s or %s", cfg.Engine, parsed.Scheme, schemeHTTP, schemeHTTPS)
	}
	if parsed.Fragment != "" {
		return nil, 0, fmt.Errorf("%s dsn takes no fragment", cfg.Engine)
	}
	if parsed.Port() == "" {
		return parsed, port, nil
	}
	number, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil {
		return nil, 0, fmt.Errorf("parse the port of the %s dsn: %w", cfg.Engine, err)
	}
	return parsed, uint16(number), nil
}
