package sql

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestParseDSN(t *testing.T) {
	t.Parallel()

	tests := map[string]DSN{
		"mysql://u:p@h:3307/db":                 {User: "u", Password: "p", Host: "h", Port: 3307, Database: "db"},
		"postgresql://h":                        {Host: "h"},
		"mariadb://u@h/":                        {User: "u", Host: "h"},
		"mysql://user@host:p@ssw0rd@h:1/db":     {User: "user@host", Password: "p@ssw0rd", Host: "h", Port: 1, Database: "db"},
		"mysql://u:p%40%3A%2F%25%3F%23@h/d%20b": {User: "u", Password: "p@:/%?#", Host: "h", Database: "d b"},
		"mysql://u:100%@h":                      {User: "u", Password: "100%", Host: "h"},
		"mysql://u:50%zz|^{}\"<>@h":             {User: "u", Password: `50%zz|^{}"<>`, Host: "h"},
		"mysql://u:blåbær@h":                    {User: "u", Password: "blåbær", Host: "h"},
		"mysql://u:p@[2001:db8::1]:3306/db":     {User: "u", Password: "p", Host: "2001:db8::1", Port: 3306, Database: "db"},
		"mysql://[::1]":                         {Host: "::1"},
		"mysql://h:/db#fragment":                {Host: "h", Database: "db"},
		" mysql://h/db\n":                       {Host: "h", Database: "db"},
		"postgres://%2Fvar%2Frun/db":            {Host: "/var/run", Database: "db"},
		"postgres:///db?host=/tmp":              {Database: "db", Parameters: []Parameter{{"host", "/tmp"}}},
		"mysql://h?a=1+2&a=%2B&&b":              {Host: "h", Parameters: []Parameter{{"a", "1 2"}, {"a", "+"}, {"b", ""}}},
	}
	for dsn, want := range tests {
		t.Run(dsn, func(t *testing.T) {
			t.Parallel()
			got, err := ParseDSN(config.MySQL, dsn)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestParseDSNErrorsHideTheDSN(t *testing.T) {
	t.Parallel()

	for _, dsn := range []string{
		"user:hunter2@tcp(h:3306)/db", "mysql://u:hunter2@h:99999", "mysql://u:hunter2/x@h", "mysql://u:hunter2@[::1",
		"mysql://u:hunter2@[::1]x", "mysql://u:hunter2%ff@h", "hunter2",
	} {
		_, err := ParseDSN(config.MySQL, dsn)
		if err == nil {
			t.Errorf("%s: no error", dsn)
			continue
		}
		if !strings.HasPrefix(err.Error(), "parse the mysql dsn: ") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", dsn, err)
		}
	}
}
