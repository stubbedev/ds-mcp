package postgres

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgpassfile"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

type sslMode uint8

const (
	sslDisable sslMode = iota
	sslPrefer
	sslRequire
	sslVerifyCA
	sslVerifyFull
)

// sslModes treats allow like disable, as this server always has.
var sslModes = map[string]sslMode{
	"disable":     sslDisable,
	"allow":       sslDisable,
	"prefer":      sslPrefer,
	"require":     sslRequire,
	"verify-ca":   sslVerifyCA,
	"verify-full": sslVerifyFull,
}

const (
	parameterApplication = "application_name"
	parameterOptions     = "options"
	optionPrefix         = parameterOptions + "["
	optionSuffix         = "]"
	readOnlyOption       = "default_transaction_read_only=on"

	// blankConfig keeps PG* variables that only pgx knows from failing the
	// parser; every field it fills is set again.
	blankConfig = "host=blank port=1 user=blank password=blank sslmode=disable sslcertmode=allow sslnegotiation=postgres " +
		"connect_timeout=0 target_session_attrs=any min_protocol_version=3.0 max_protocol_version=3.0 " +
		"channel_binding=prefer require_auth=''"

	// floatDigits makes servers before version 12 print floats exactly.
	floatDigits = "3"

	unknownUser       = "unknown"
	passwordFile      = ".pgpass"
	othersPermissions = 0o077
)

var sessionParameters = map[string]string{
	"DateStyle":          "ISO, MDY",
	"client_encoding":    "UTF8",
	"TimeZone":           "UTC",
	"extra_float_digits": floatDigits,
}

var socketDirectories = []string{"/var/run/postgresql", "/private/tmp", "/tmp"}

type environment struct {
	config.Environment
	userName func() (string, error)
	exists   func(path string) bool
}

func processEnvironment() environment {
	return environment{
		Environment: config.ProcessEnvironment(),
		userName: func() (string, error) {
			current, err := user.Current()
			if err != nil {
				return "", err
			}
			return current.Username, nil
		},
		exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
	}
}

func (e environment) text(name string) string {
	value, _ := e.Lookup(name)
	return value
}

// options are what a DSN, the config fields and the PG* variables say.
type options struct {
	host         string
	hostAddress  string
	port         uint16
	user         string
	password     string
	database     string
	ssl          sslMode
	certificates sql.Certificates
	application  string
	startup      []string
}

func newOptions(cfg config.Source, env environment, log *slog.Logger) (options, error) {
	o := options{
		user:         env.text("PGUSER"),
		password:     env.text("PGPASSWORD"),
		database:     env.text("PGDATABASE"),
		ssl:          sslPrefer,
		certificates: sql.Certificates{Authority: env.text("PGSSLROOTCERT"), Client: env.text("PGSSLCERT"), ClientKey: env.text("PGSSLKEY")},
		application:  env.text("PGAPPNAME"),
	}
	if mode, ok := sslModes[strings.ToLower(env.text("PGSSLMODE"))]; ok {
		o.ssl = mode
	}
	if startup := env.text("PGOPTIONS"); startup != "" {
		o.startup = []string{startup}
	}
	if cfg.DSN == "" {
		o.applyFields(cfg)
	} else if err := o.applyDSN(cfg.DSN, log); err != nil {
		return options{}, err
	}
	o.applyDefaults(cfg, env)
	if o.password == "" {
		password, err := env.filedPassword(o, log)
		if err != nil {
			return options{}, err
		}
		o.password = password
	}
	if cfg.ReadOnly {
		o.setOption(readOnlyOption)
	}
	return o, nil
}

func (o *options) applyFields(cfg config.Source) {
	o.host = cmp.Or(cfg.Host, config.DefaultHost)
	o.port = cmp.Or(cfg.Port, cfg.Engine.DefaultPort())
	o.user = cmp.Or(cfg.User, o.user)
	o.password = cmp.Or(cfg.Password, o.password)
	o.database = cmp.Or(cfg.Database, o.database)
}

func (o *options) applyDSN(text string, log *slog.Logger) error {
	dsn, err := sql.ParseDSN(config.Postgres, text)
	if err != nil {
		return err
	}
	o.host, o.port = dsn.Host, dsn.Port
	o.user = cmp.Or(dsn.User, o.user)
	o.password = cmp.Or(dsn.Password, o.password)
	o.database = cmp.Or(dsn.Database, o.database)
	for _, parameter := range dsn.Parameters {
		known, err := o.apply(parameter)
		if err != nil {
			return fmt.Errorf("parse the postgres dsn: %w", err)
		}
		if !known {
			log.Warn("the postgres dsn has an unknown parameter, which is ignored", slog.String("parameter", parameter.Name))
		}
	}
	return nil
}

func (o *options) apply(p sql.Parameter) (known bool, err error) {
	switch p.Name {
	case sql.ParameterSSLMode, sql.ParameterSSLModeDashed:
		o.ssl, err = sql.Choose(p, sslModes)
	case config.FieldHost:
		o.host = p.Value
	case "hostaddr":
		if net.ParseIP(p.Value) == nil {
			return true, p.Invalid()
		}
		o.hostAddress = p.Value
	case config.FieldPort:
		o.port, err = sql.ParsePort(p.Value)
	case "dbname":
		o.database = p.Value
	case config.FieldUser:
		o.user = p.Value
	case config.FieldPassword:
		o.password = p.Value
	case parameterApplication:
		o.application = p.Value
	case parameterOptions:
		o.startup = append(o.startup, p.Value)
	default:
		if name, ok := strings.CutPrefix(p.Name, optionPrefix); ok {
			if name, ok = strings.CutSuffix(name, optionSuffix); ok {
				o.setOption(name + "=" + p.Value)
			}
			return ok, nil
		}
		if o.certificates.Set(p) {
			return true, nil
		}
		return p.CheckStatementCache()
	}
	return true, err
}

func (o *options) setOption(assignment string) {
	o.startup = append(o.startup, "-c "+strings.NewReplacer(`\`, `\\`, " ", `\ `).Replace(assignment))
}

func (o *options) applyDefaults(cfg config.Source, env environment) {
	if o.port == 0 {
		o.port, _ = sql.ParsePort(env.text("PGPORT"))
	}
	o.port = cmp.Or(o.port, cfg.Engine.DefaultPort())
	if o.host == "" {
		o.host = env.text("PGHOST")
		o.hostAddress = cmp.Or(o.hostAddress, env.text("PGHOSTADDR"))
	}
	if o.host == "" && cfg.SSH == nil && cfg.Docker == nil {
		o.host = env.socketDirectory(o.port)
	}
	o.host = cmp.Or(o.host, config.DefaultHost)
	if o.user == "" {
		o.user = unknownUser
		if name, err := env.userName(); err == nil {
			o.user = name
		}
	}
}

func (e environment) socketDirectory(port uint16) string {
	for _, directory := range socketDirectories {
		if _, socket := pgconn.NetworkAddress(directory, port); e.exists(socket) {
			return directory
		}
	}
	return ""
}

// filedPassword reads the password files of libpq, which are optional.
func (e environment) filedPassword(o options, log *slog.Logger) (string, error) {
	files := []string{e.text("PGPASSFILE")}
	if home, err := e.HomeDir(); err == nil {
		files = append(files, filepath.Join(home, passwordFile))
	}
	hosts := []string{o.host}
	if o.host == config.DefaultHost {
		hosts = append(hosts, config.Localhost)
	}
	for _, file := range files {
		if file == "" {
			continue
		}
		passwords, err := readPasswords(file, log)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read the postgres password file: %w", err)
		}
		for _, host := range hosts {
			if password := passwords.FindPassword(host, strconv.Itoa(int(o.port)), o.database, o.user); password != "" {
				return password, nil
			}
		}
	}
	return "", nil
}

func readPasswords(path string, log *slog.Logger) (*pgpassfile.Passfile, error) {
	file, err := os.Open(path) //nolint:gosec // the user names the password file
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && info.Mode()&othersPermissions != 0 {
		log.Warn("the postgres password file is ignored because other users can read it", slog.String(config.FieldPath, path))
		return new(pgpassfile.Passfile), nil
	}
	return pgpassfile.ParsePassfile(file)
}

func (o options) poolConfig(dialer dial.Dialer, connectTimeout time.Duration) (*pgxpool.Config, error) {
	pool, err := pgxpool.ParseConfig(blankConfig)
	if err != nil {
		return nil, fmt.Errorf("prepare the postgres connection: %w", err)
	}
	pool.MaxConns = sql.MaxConnections
	pool.MinConns = 0
	pool.MaxConnIdleTime = sql.IdleTimeout

	c := &pool.ConnConfig.Config
	c.Host, c.Port = o.host, o.port
	c.User, c.Password, c.Database = o.user, o.password, o.database
	c.ConnectTimeout = connectTimeout
	c.DialFunc = dialer.DialContext
	c.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{cmp.Or(o.hostAddress, host)}, nil
	}
	c.RuntimeParams = o.runtimeParameters()
	return pool, o.secure(c)
}

func (o options) runtimeParameters() map[string]string {
	parameters := maps.Clone(sessionParameters)
	if o.application != "" {
		parameters[parameterApplication] = o.application
	}
	if len(o.startup) > 0 {
		parameters[parameterOptions] = strings.Join(o.startup, " ")
	}
	return parameters
}

func (o options) secure(c *pgconn.Config) error {
	c.TLSConfig, c.Fallbacks = nil, nil
	if network, _ := pgconn.NetworkAddress(o.host, o.port); o.ssl == sslDisable || network != dial.NetworkTCP {
		return nil
	}
	secured, err := o.tls()
	if err != nil {
		return fmt.Errorf("configure TLS for postgres: %w", err)
	}
	c.TLSConfig = secured
	if o.ssl == sslPrefer {
		c.Fallbacks = []*pgconn.FallbackConfig{{Host: o.host, Port: o.port}}
	}
	return nil
}

func (o options) tls() (*tls.Config, error) {
	verify := map[sslMode]sql.Verification{sslVerifyCA: sql.VerifyChain, sslVerifyFull: sql.VerifyHost}[o.ssl]
	return o.certificates.TLS(verify, o.host)
}
