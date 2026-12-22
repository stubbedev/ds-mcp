package mysql

import (
	"cmp"
	"context"
	"crypto/tls"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

type sslMode uint8

const (
	sslDisabled sslMode = iota
	sslPreferred
	sslRequired
	sslVerifyCA
	sslVerifyIdentity
)

var sslModes = map[string]sslMode{
	"disabled":        sslDisabled,
	"preferred":       sslPreferred,
	"required":        sslRequired,
	"verify_ca":       sslVerifyCA,
	"verify_identity": sslVerifyIdentity,
}

const (
	defaultUser     = "root"
	defaultCharset  = "utf8mb4"
	defaultTimeZone = "+00:00"

	sessionStatement = "SET sql_mode=(SELECT CONCAT(@@sql_mode, ',PIPES_AS_CONCAT,NO_ENGINE_SUBSTITUTION')), time_zone=%s, NAMES %s"
	collateClause    = " COLLATE "
	readOnlySession  = "SET SESSION TRANSACTION READ ONLY"
)

type options struct {
	host         string
	port         uint16
	socket       string
	user         string
	password     string
	database     string
	ssl          sslMode
	certificates sql.Certificates
	serverName   string
	charset      string
	collation    string
	timeZone     string
	readOnly     bool
}

func newOptions(cfg config.Source) (options, error) {
	o := options{
		host:     cfg.Host,
		port:     cfg.Port,
		user:     cfg.User,
		password: cfg.Password,
		database: cfg.Database,
		ssl:      sslPreferred,
		charset:  defaultCharset,
		timeZone: defaultTimeZone,
		readOnly: cfg.ReadOnly,
	}
	if cfg.DSN != "" {
		if err := o.applyDSN(cfg.Engine, cfg.DSN); err != nil {
			return options{}, err
		}
	}
	o.host = cmp.Or(o.host, config.DefaultHost)
	o.port = cmp.Or(o.port, cfg.Engine.DefaultPort())
	o.user = cmp.Or(o.user, defaultUser)
	return o, nil
}

func (o *options) applyDSN(engine config.Engine, text string) error {
	dsn, err := sql.ParseDSN(engine, text)
	if err != nil {
		return err
	}
	o.host, o.port = dsn.Host, dsn.Port
	o.user, o.password, o.database = dsn.User, dsn.Password, dsn.Database
	for _, parameter := range dsn.Parameters {
		if err := o.apply(parameter); err != nil {
			return fmt.Errorf("parse the %s dsn: %w", engine, err)
		}
	}
	return nil
}

func (o *options) apply(p sql.Parameter) (err error) {
	switch p.Name {
	case sql.ParameterSSLMode, sql.ParameterSSLModeDashed:
		o.ssl, err = sql.Choose(p, sslModes)
	case "charset":
		o.charset = p.Value
	case "collation":
		o.collation = p.Value
	case "tls-sni-servername":
		o.serverName = p.Value
	case "socket":
		o.socket = p.Value
	case "timezone", "time-zone":
		o.timeZone = p.Value
	default:
		if !o.certificates.Set(p) {
			_, err = p.CheckStatementCache()
		}
	}
	return err
}

func (o options) driverConfig(dialer dial.Dialer) (*mysql.Config, error) {
	c := mysql.NewConfig()
	c.User, c.Passwd, c.DBName = o.user, o.password, o.database
	c.Net, c.Addr = dial.NetworkTCP, net.JoinHostPort(o.host, strconv.Itoa(int(o.port)))
	if o.socket != "" {
		c.Net, c.Addr = dial.NetworkUnix, o.socket
	}
	c.DialFunc = dialer.DialContext
	c.ClientFoundRows = true
	c.Logger = new(mysql.NopLogger)
	if o.ssl == sslDisabled {
		return c, nil
	}
	secured, err := o.tls()
	if err != nil {
		return nil, fmt.Errorf("configure TLS for mysql: %w", err)
	}
	c.TLS = secured
	c.AllowFallbackToPlaintext = o.ssl == sslPreferred
	return c, nil
}

func (o options) tls() (*tls.Config, error) {
	verify := map[sslMode]sql.Verification{sslVerifyCA: sql.VerifyChain, sslVerifyIdentity: sql.VerifyHost}[o.ssl]
	return o.certificates.TLS(verify, cmp.Or(o.serverName, o.host))
}

func (o options) sessionStatements() []string {
	names := quoteText(o.charset)
	if o.collation != "" {
		names += collateClause + quoteText(o.collation)
	}
	statements := []string{fmt.Sprintf(sessionStatement, quoteText(o.timeZone), names)}
	if o.readOnly {
		statements = append(statements, readOnlySession)
	}
	return statements
}

func quoteText(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(text) + "'"
}

// connector prepares the session of every new connection.
type connector struct {
	driver.Connector
	statements []string
	timeout    time.Duration
}

func newConnector(cfg config.Source, dialer dial.Dialer) (driver.Connector, error) {
	o, err := newOptions(cfg)
	if err != nil {
		return nil, err
	}
	driverConfig, err := o.driverConfig(dialer)
	if err != nil {
		return nil, err
	}
	base, err := mysql.NewConnector(driverConfig)
	if err != nil {
		return nil, fmt.Errorf("prepare the mysql connection: %w", err)
	}
	return connector{Connector: base, statements: o.sessionStatements(), timeout: cfg.ConnectTimeout()}, nil
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	for _, statement := range c.statements {
		if err := execute(ctx, conn, statement); err != nil {
			return nil, errors.Join(fmt.Errorf("set up the session: %w", err), conn.Close())
		}
	}
	return conn, nil
}

func execute(ctx context.Context, conn driver.Conn, statement string) error {
	executor, ok := conn.(driver.ExecerContext)
	if !ok {
		return unexpectedConnection(conn)
	}
	_, err := executor.ExecContext(ctx, statement, nil)
	return err
}

func unexpectedConnection(connection any) error {
	return fmt.Errorf("the driver returned the connection type %T", connection)
}
