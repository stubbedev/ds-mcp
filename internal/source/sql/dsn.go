package sql

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	ParameterSSLMode       = "sslmode"
	ParameterSSLModeDashed = "ssl-mode"

	schemeEnd      = "://"
	replacement    = "\uFFFD"
	escapeLength   = 3
	statementCache = "statement-cache-capacity"
)

// DSN is a connection URL. It accepts what browsers accept, because users have
// passwords in their config that net/url refuses, such as "100%" or "blåbær".
type DSN struct {
	User       string
	Password   string
	Host       string
	Port       uint16
	Database   string
	Parameters []Parameter
}

type Parameter struct{ Name, Value string }

// ParseDSN never quotes the DSN in an error: it holds the password.
func ParseDSN(engine config.Engine, dsn string) (DSN, error) {
	fail := func(problem string) (DSN, error) {
		return DSN{}, fmt.Errorf("parse the %s dsn: %s", engine, problem)
	}
	dsn = strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(strings.TrimSpace(dsn))
	_, rest, ok := strings.Cut(dsn, schemeEnd)
	if !ok {
		return fail(fmt.Sprintf("it is not a URL such as %s://user:password@host:%d/database", engine, engine.DefaultPort()))
	}
	rest, _, _ = strings.Cut(rest, "#")
	rest, query, _ := strings.Cut(rest, "?")
	authority, path, _ := strings.Cut(rest, "/")

	var parsed DSN
	credentials, address, ok := strings.CutLast(authority, "@")
	if !ok {
		credentials, address = "", authority
	}
	user, password, _ := strings.Cut(credentials, ":")
	parsed.User, parsed.Password = Unescape(user), Unescape(password)
	host, port, err := splitAddress(address)
	if err != nil {
		return fail(err.Error())
	}
	parsed.Host, parsed.Port = Unescape(host), port
	parsed.Database = Unescape(strings.TrimLeft(path, "/"))
	for _, part := range []string{parsed.User, parsed.Password, parsed.Host, parsed.Database} {
		if !utf8.ValidString(part) {
			return fail("a percent-encoded part is not UTF-8")
		}
	}
	parsed.Parameters = ParseParameters(query)
	return parsed, nil
}

var (
	errPort      = errors.New("the port is not a number up to 65535; percent-encode special characters in the user and password")
	errOpenIPv6  = errors.New("the IPv6 address has no closing bracket")
	ipv6Brackets = [2]string{"[", "]"}
)

func splitAddress(address string) (host string, port uint16, err error) {
	host, text, _ := strings.Cut(address, ":")
	if inner, ok := strings.CutPrefix(address, ipv6Brackets[0]); ok {
		if host, text, ok = strings.Cut(inner, ipv6Brackets[1]); !ok {
			return "", 0, errOpenIPv6
		}
		if text != "" && text[0] != ':' {
			return "", 0, errPort
		}
		text = strings.TrimPrefix(text, ":")
	}
	port, err = ParsePort(cmp.Or(text, "0"))
	return host, port, err
}

func ParsePort(text string) (uint16, error) {
	port, err := strconv.ParseUint(text, 10, 16)
	if err != nil {
		return 0, errPort
	}
	return uint16(port), nil
}

// ParseParameters keeps the order and repetitions of a form-encoded query.
func ParseParameters(query string) []Parameter {
	var parameters []Parameter
	for pair := range strings.SplitSeq(query, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(strings.ReplaceAll(pair, "+", " "), "=")
		parameters = append(parameters, Parameter{
			Name:  strings.ToValidUTF8(Unescape(name), replacement),
			Value: strings.ToValidUTF8(Unescape(value), replacement),
		})
	}
	return parameters
}

// Unescape leaves a percent sign that starts no escape as it is.
func Unescape(text string) string {
	if !strings.Contains(text, "%") {
		return text
	}
	var out strings.Builder
	for len(text) > 0 {
		if text[0] == '%' && len(text) >= escapeLength {
			if decoded, err := url.PathUnescape(text[:escapeLength]); err == nil {
				out.WriteString(decoded)
				text = text[escapeLength:]
				continue
			}
		}
		out.WriteByte(text[0])
		text = text[1:]
	}
	return out.String()
}

// CheckStatementCache accepts the size of a cache these drivers do not need.
func (p Parameter) CheckStatementCache() (known bool, err error) {
	if p.Name != statementCache {
		return false, nil
	}
	if _, err := strconv.ParseUint(p.Value, 10, 64); err != nil {
		return true, p.Invalid()
	}
	return true, nil
}

func (p Parameter) Invalid() error {
	return fmt.Errorf("the dsn parameter `%s` has the invalid value %q", p.Name, p.Value)
}

// Choose looks the lower-cased value up in the values a parameter can have.
func Choose[T any](p Parameter, choices map[string]T) (T, error) {
	choice, ok := choices[strings.ToLower(p.Value)]
	if !ok {
		return choice, p.Invalid()
	}
	return choice, nil
}
