package mssql

import (
	"maps"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/source/sql/sqltest"
)

func TestParseConnectionString(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]connectionString{
		"":                                  {},
		" ;; a = b ; ":                      {"a": "b"},
		"User Id=sa;USER ID=me":             {"user id": "me"},
		"Password=abc==":                    {"password": "abc=="},
		"a==b=c":                            {"a=b": "c"},
		"p=P@ss:w/rd#1;x=":                  {"p": "P@ss:w/rd#1", "x": ""},
		`p='a;b''c"=d' ;x=1`:                {"p": `a;b'c"=d`, "x": "1"},
		`p="a;b""c'";x=1`:                   {"p": `a;b"c'`, "x": "1"},
		`p='';x=""`:                         {"p": "", "x": ""},
		`p={a;b'"=} ; x = 1`:                {"p": `a;b'"=`, "x": "1"},
		`p= ' lead';q=in'side`:              {"p": " lead", "q": "in'side"},
		"p=blåbær":                          {"p": "blåbær"},
		"Server=tcp:db,1433;\nDatabase = x": {"server": "tcp:db,1433", "database": "x"},
	} {
		got, err := parseConnectionString(text)
		if err != nil || !maps.Equal(got, want) {
			t.Errorf("%q: got %q, %v; want %q", text, got, err, want)
		}
	}
}

func TestNewOptions(t *testing.T) {
	t.Parallel()
	local := options{host: "db", port: 1433, application: config.AppName}
	with := func(change func(*options)) options {
		o := local
		change(&o)
		return o
	}
	for _, test := range []struct {
		cfg  config.Source
		want options
	}{
		{config.Source{}, options{host: "127.0.0.1", port: 1433, application: config.AppName, encryption: msdsn.EncryptionRequired}},
		{config.Source{Host: "h", Port: 5, User: "u", Password: "p;", Database: "d"}, options{host: "h", port: 5, user: "u", password: "p;", database: "d", application: config.AppName, encryption: msdsn.EncryptionRequired}},
		{config.Source{DSN: "Server=tcp:db,1433"}, local},
		{config.Source{DSN: "data source=TCP:db"}, local},
		{config.Source{DSN: "Server=db , 99"}, with(func(o *options) { o.port = 99 })},
		{config.Source{DSN: `Server=db\SQLEXPRESS,99`}, with(func(o *options) { o.port = 99 })},
		{config.Source{DSN: "Server=(local),5"}, with(func(o *options) { o.host, o.port = "localhost", 5 })},
		{config.Source{DSN: "Server=."}, with(func(o *options) { o.host = "localhost" })},
		{config.Source{DSN: "Database=x"}, with(func(o *options) { o.host, o.database = "localhost", "x" })},
		{config.Source{DSN: "Server=[::1],5"}, with(func(o *options) { o.host, o.port = "::1", 5 })},
		{config.Source{DSN: "Server=db;UID=u;PWD=p;Initial Catalog=d"}, with(func(o *options) { o.user, o.password, o.database = "u", "p", "d" })},
		{config.Source{DSN: "Server=db;User=u;Password=p;IntegratedSecurity=SSPI"}, with(func(o *options) { o.user, o.password = "u", "p" })},
		{config.Source{DSN: "Server=db;Integrated Security=false"}, local},
		{config.Source{DSN: "Server=db;Encrypt=False;MultipleActiveResultSets=true"}, local},
		{config.Source{DSN: "Server=db;ENCRYPT=yes;TrustServerCertificate=true"}, with(func(o *options) { o.encryption, o.trust = msdsn.EncryptionRequired, true })},
		{config.Source{DSN: "Server=db;Encrypt=DANGER_PLAINTEXT"}, with(func(o *options) { o.encryption = msdsn.EncryptionDisabled })},
		{config.Source{DSN: "Server=db;TrustServerCertificateCA=/ca.pem;HostNameInCertificate=x"}, with(func(o *options) { o.authority, o.certificateHost = "/ca.pem", "x" })},
		{config.Source{DSN: "Server=db;ApplicationIntent=ReadOnly;Application Name=a;Workstation ID=w"}, with(func(o *options) { o.readOnlyIntent, o.application, o.workstation = true, "a", "w" })},
	} {
		test.cfg.Engine = config.MSSQL
		if got, err := newOptions(test.cfg); err != nil || got != test.want {
			t.Errorf("%s:\n got %+v, %v\nwant %+v", test.cfg.DSN, got, err, test.want)
		}
	}
}

func TestRefusedConnectionStrings(t *testing.T) {
	t.Parallel()
	for dsn, mention := range map[string]string{
		"Password=hunter2;Server":                                   "`=`",
		"Password=hunter2;=x":                                       "empty",
		"Password='hunter2":                                         "quote is not closed",
		`Password="hunter2`:                                         "quote is not closed",
		"Password={hunter2":                                         "brace is not closed",
		"Password='hunter2'x":                                       "after a quoted value",
		"sqlserver://sa:hunter2@h":                                  "ADO.NET connection string",
		`Password=hunter2;Server=db\EXPRESS`:                        "EXPRESS",
		"Password=hunter2;Server=db,x":                              "port",
		"Password=hunter2;Server=db,1,2":                            "port",
		"Password=hunter2;Encrypt=maybe":                            "Encrypt",
		"Password=hunter2;Encrypt=strict":                           "strict",
		"Password=hunter2;TrustServerCertificate=x":                 "TrustServerCertificate",
		"Password=hunter2;IntegratedSecurity=SSPI":                  "User Id",
		"Password=hunter2;Integrated Security=true":                 "IntegratedSecurity",
		"TrustServerCertificate=true;TrustServerCertificateCA=/x":   "exclude",
		"Password=hunter2;TrustServerCertificateCA=/does/not/exist": "authority",
	} {
		_, err := New(config.Source{Engine: config.MSSQL, DSN: dsn}, &sqltest.Dialer{})
		sqltest.WantError(t, err, mention)
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the password: %v", err)
		}
	}
}
