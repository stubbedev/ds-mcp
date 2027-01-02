package mssql

import (
	"cmp"
	"crypto/tls"
	"fmt"
	"strings"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/dial"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	keyServer     = "server"
	keyEncrypt    = "Encrypt"
	keyTrust      = "TrustServerCertificate"
	keyAuthority  = "TrustServerCertificateCA"
	keyIntegrated = "IntegratedSecurity"

	encryptNothing     = "danger_plaintext"
	encryptBeforeLogin = "strict"
	integratedWindows  = "sspi"
	intentReadOnly     = "readonly"

	protocolPrefix = dial.NetworkTCP + ":"
	localServer    = "(local)"
	localDot       = "."
)

type options struct {
	host            string
	port            uint16
	user            string
	password        string
	database        string
	application     string
	workstation     string
	encryption      msdsn.Encryption
	trust           bool
	authority       string
	certificateHost string
	readOnlyIntent  bool
}

func newOptions(cfg config.Source) (options, error) {
	o := options{
		host:       cmp.Or(cfg.Host, config.DefaultHost),
		port:       cmp.Or(cfg.Port, cfg.Engine.DefaultPort()),
		user:       cfg.User,
		password:   cfg.Password,
		database:   cfg.Database,
		encryption: msdsn.EncryptionRequired,
	}
	if cfg.DSN == "" {
		o.application = config.AppName
		return o, nil
	}
	pairs, err := parseConnectionString(cfg.DSN)
	if err == nil {
		o, err = pairs.options(cfg.Engine)
	}
	if err != nil {
		return options{}, fmt.Errorf("parse the %s dsn, which is an ADO.NET connection string such as Server=tcp:host,%d;User Id=user;Password='p;w': %w",
			cfg.Engine, cfg.Engine.DefaultPort(), err)
	}
	return o, nil
}

func (c connectionString) options(engine config.Engine) (o options, err error) {
	o = options{
		user:            c.first("uid", "username", config.FieldUser, "user id"),
		password:        c.first(config.FieldPassword, "pwd"),
		database:        c.first(config.FieldDatabase, "initial catalog", "databasename"),
		application:     cmp.Or(c.first("application name", "applicationname"), config.AppName),
		workstation:     c.first("workstation id", "workstationid"),
		authority:       c.first(strings.ToLower(keyAuthority)),
		certificateHost: c.first("hostnameincertificate", "hostname in certificate"),
		readOnlyIntent:  strings.EqualFold(c.first("applicationintent"), intentReadOnly),
	}
	if err := c.refuseIntegrated(o.user); err != nil {
		return options{}, err
	}
	if o.host, o.port, err = splitServer(c.first(keyServer, "data source"), engine); err != nil {
		return options{}, err
	}
	if o.encryption, err = c.encryption(); err != nil {
		return options{}, err
	}
	if o.trust, err = c.truth(keyTrust); err != nil {
		return options{}, err
	}
	if o.trust && o.authority != "" {
		return options{}, fmt.Errorf("%s and %s exclude each other", keyTrust, keyAuthority)
	}
	return o, nil
}

// refuseIntegrated lets a connection string with a login pass, which is then used as a SQL Server login.
func (c connectionString) refuseIntegrated(user string) error {
	value := c.first(strings.ToLower(keyIntegrated), "integrated security")
	wanted, _ := config.ParseBool(value)
	if user == "" && (wanted || strings.EqualFold(value, integratedWindows)) {
		return fmt.Errorf("%s is not supported; give a SQL Server login with User Id and Password", keyIntegrated)
	}
	return nil
}

func (c connectionString) truth(key string) (bool, error) {
	value, given := c[strings.ToLower(key)]
	if !given {
		return false, nil
	}
	truth, known := config.ParseBool(strings.TrimSpace(value))
	if !known {
		return false, fmt.Errorf("%s has the invalid value %q; use true or false", key, value)
	}
	return truth, nil
}

// encryption protects at least the login, unless plain text is asked for.
func (c connectionString) encryption() (msdsn.Encryption, error) {
	switch strings.ToLower(c.first(strings.ToLower(keyEncrypt))) {
	case encryptNothing:
		return msdsn.EncryptionDisabled, nil
	case encryptBeforeLogin:
		return 0, fmt.Errorf("%s=%s is not supported; use %s=true", keyEncrypt, encryptBeforeLogin, keyEncrypt)
	}
	all, err := c.truth(keyEncrypt)
	if all {
		return msdsn.EncryptionRequired, err
	}
	return msdsn.EncryptionOff, err
}

func splitServer(server string, engine config.Engine) (host string, port uint16, err error) {
	if len(server) >= len(protocolPrefix) && strings.EqualFold(server[:len(protocolPrefix)], protocolPrefix) {
		server = server[len(protocolPrefix):]
	}
	address, service, hasPort := strings.Cut(server, ",")
	host, instance, named := strings.Cut(strings.TrimSpace(address), `\`)
	port = engine.DefaultPort()
	if hasPort {
		if port, err = sql.ParsePort(strings.TrimSpace(service)); err != nil {
			return "", 0, err
		}
	} else if named {
		return "", 0, fmt.Errorf(`the port of the instance %q is unknown, because the SQL Server Browser is not supported; write Server=%s,port`, instance, host)
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == localDot || host == localServer {
		host = config.Localhost
	}
	return host, port, nil
}

func (o options) driverConfig() (msdsn.Config, error) {
	c := msdsn.Config{
		Host:                      o.host,
		Port:                      uint64(o.port),
		User:                      o.user,
		Password:                  o.password,
		Database:                  o.database,
		AppName:                   o.application,
		Workstation:               o.workstation,
		Encryption:                o.encryption,
		HostInCertificateProvided: o.certificateHost != "",
		ReadOnlyIntent:            o.readOnlyIntent,
		Protocols:                 []string{dial.NetworkTCP},
		// The connector bounds dialing and the login together.
		DialTimeout: -1,
	}
	if o.encryption == msdsn.EncryptionDisabled {
		return c, nil
	}
	secured, err := o.tls()
	if err != nil {
		return msdsn.Config{}, fmt.Errorf("configure TLS for %s: %w", config.MSSQL, err)
	}
	c.TLSConfig = secured
	return c, nil
}

// tls checks the certificate itself, because the driver keeps only the text of
// an error and the user must learn how to accept a certificate.
func (o options) tls() (*tls.Config, error) {
	host := cmp.Or(o.certificateHost, o.host)
	if o.trust {
		return sql.Certificates{}.TLS(sql.VerifyNothing, host)
	}
	c, err := sql.Certificates{Authority: o.authority}.TLS(sql.VerifyHost, host)
	if err != nil {
		return nil, err
	}
	c.InsecureSkipVerify = true //nolint:gosec // VerifyConnection checks the chain and the name
	c.VerifyConnection = func(state tls.ConnectionState) error {
		// Read-only routing connects to another host with its own name.
		name := cmp.Or(o.certificateHost, state.ServerName, o.host)
		if err := sql.VerifyCertificate(state, c.RootCAs, name); err != nil {
			return fmt.Errorf("the certificate of %s is not trusted: %w; name its authority with %s=/path/ca.pem in the `dsn`, or accept any certificate with %s=true",
				name, err, keyAuthority, keyTrust)
		}
		return nil
	}
	return c, nil
}
