package redis

import (
	"cmp"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	defaultDatabase = "0"
	databaseBits    = 31

	schemeRedis     = string(config.Redis)
	schemeValkey    = string(config.Valkey)
	tlsSuffix       = "s"
	schemeRedisTLS  = schemeRedis + tlsSuffix
	schemeValkeyTLS = schemeValkey + tlsSuffix

	protocolParameter = "protocol"
)

type endpoint struct {
	address  string
	user     string
	password string
	database int
	tls      *tls.Config
}

func newEndpoint(cfg config.Source) (endpoint, error) {
	fromDSN, secure, err := parseDSN(cfg.DSN)
	if err != nil {
		return endpoint{}, err
	}
	database, err := parseDatabase(cmp.Or(cfg.Database, fromDSN.Database, defaultDatabase))
	if err != nil {
		return endpoint{}, err
	}
	host := cmp.Or(cfg.Host, fromDSN.Host, config.DefaultHost)
	port := cmp.Or(cfg.Port, fromDSN.Port, cfg.Engine.DefaultPort())
	e := endpoint{
		address:  net.JoinHostPort(host, strconv.Itoa(int(port))),
		user:     cmp.Or(cfg.User, fromDSN.User),
		password: cmp.Or(cfg.Password, fromDSN.Password),
		database: database,
	}
	if secure {
		e.tls = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	return e, nil
}

func parseDSN(dsn string) (fields config.Source, secure bool, err error) {
	if dsn == "" {
		return config.Source{}, false, nil
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		// The parser's error quotes the DSN, password included.
		return config.Source{}, false, errors.New("parse redis dsn: not a valid URL; percent-encode special characters in the user and password")
	}
	switch parsed.Scheme {
	case schemeRedis, schemeValkey:
	case schemeRedisTLS, schemeValkeyTLS:
		secure = true
	default:
		return config.Source{}, false, fmt.Errorf("redis dsn has scheme %q; use %s, %s, %s or %s", parsed.Scheme, schemeRedis, schemeRedisTLS, schemeValkey, schemeValkeyTLS)
	}
	parameters := parsed.Query()
	parameters.Del(protocolParameter)
	if len(parameters) > 0 || parsed.Fragment != "" {
		return config.Source{}, false, errors.New("redis dsn takes no parameters or fragment; put the database in the path, e.g. redis://host:6379/3")
	}
	fields = config.Source{
		Host:     parsed.Hostname(),
		User:     parsed.User.Username(),
		Database: strings.Trim(parsed.Path, "/"),
	}
	fields.Password, _ = parsed.User.Password()
	if port := parsed.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return config.Source{}, false, fmt.Errorf("parse the port of the redis dsn: %w", err)
		}
		fields.Port = uint16(number)
	}
	return fields, secure, nil
}

func parseDatabase(index string) (int, error) {
	database, err := strconv.ParseUint(index, 10, databaseBits)
	if err != nil {
		return 0, fmt.Errorf("redis database %q is not a database number such as 0 or 3", index)
	}
	return int(database), nil
}
