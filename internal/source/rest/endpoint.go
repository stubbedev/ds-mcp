package rest

import (
	"cmp"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	headerAuthorization = "Authorization"

	schemeHTTP  = "http"
	schemeHTTPS = "https"

	portHTTP  uint16 = 80
	portHTTPS uint16 = 443
)

var schemePorts = map[string]uint16{schemeHTTP: portHTTP, schemeHTTPS: portHTTPS}

type endpoint struct {
	origin string
	prefix string
	header http.Header
}

func newEndpoint(cfg config.Source) (endpoint, error) {
	dsn := &url.URL{Scheme: schemeHTTP}
	port := cfg.Engine.DefaultPort()
	if cfg.DSN != "" {
		var err error
		if dsn, port, err = parseDSN(cfg); err != nil {
			return endpoint{}, err
		}
	}
	prefix, err := parsePath(dsn.EscapedPath())
	if err != nil {
		return endpoint{}, fmt.Errorf("parse the path of the %s dsn: %w", cfg.Engine, err)
	}
	host := cmp.Or(cfg.Host, dsn.Hostname(), config.DefaultHost)
	origin := url.URL{Scheme: dsn.Scheme, Host: net.JoinHostPort(host, strconv.Itoa(int(cmp.Or(cfg.Port, port))))}
	e := endpoint{origin: origin.String(), header: credentials(cfg, dsn.User)}
	if len(prefix) > 0 {
		e.prefix = encodePath(prefix)
	}
	return e, nil
}

func parseDSN(cfg config.Source) (*url.URL, uint16, error) {
	parsed, err := url.Parse(cfg.DSN)
	if err != nil {
		// The parser's error quotes the DSN, password included.
		return nil, 0, fmt.Errorf("parse %s dsn: not a valid URL; percent-encode special characters in the user and password", cfg.Engine)
	}
	port, known := schemePorts[parsed.Scheme]
	if !known {
		return nil, 0, fmt.Errorf("%s dsn has scheme %q; use %s or %s", cfg.Engine, parsed.Scheme, schemeHTTP, schemeHTTPS)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, 0, fmt.Errorf("%s dsn takes no parameters or fragment", cfg.Engine)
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

func credentials(cfg config.Source, login *url.Userinfo) http.Header {
	carrier := http.Request{Header: http.Header{}}
	if cfg.APIKey != "" {
		d := dialects[cfg.Engine]
		carrier.Header.Set(d.keyHeader, d.keyPrefix+cfg.APIKey)
		return carrier.Header
	}
	fromDSN, _ := login.Password()
	user, password := cmp.Or(cfg.User, login.Username()), cmp.Or(cfg.Password, fromDSN)
	if user != "" || password != "" {
		carrier.SetBasicAuth(user, password)
	}
	return carrier.Header
}
