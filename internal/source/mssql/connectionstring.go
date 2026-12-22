package mssql

import (
	"errors"
	"strings"
)

const asciiSpace = " \t\n\f\r"

var errNoValue = errors.New("a key has no `=` after it")

// connectionString holds the lower-cased keys of an ADO.NET connection string.
type connectionString map[string]string

// parseConnectionString splits at semicolons. A value in quotes holds its quote
// doubled, one in braces ends at the first closing brace, and `==` in a key is
// an equals sign. The errors never quote the input: it holds the password.
func parseConnectionString(text string) (connectionString, error) {
	pairs := connectionString{}
	for {
		text = strings.TrimLeft(text, ";"+asciiSpace)
		if text == "" {
			return pairs, nil
		}
		key, rest, err := cutKey(text)
		if err != nil {
			return nil, err
		}
		value, rest, err := cutValue(strings.TrimLeft(rest, asciiSpace))
		if err != nil {
			return nil, err
		}
		pairs[key] = value
		text = rest
	}
}

func cutKey(text string) (key, rest string, err error) {
	var name strings.Builder
	for {
		end := strings.IndexAny(text, "=;")
		if end < 0 || text[end] == ';' {
			return "", "", errNoValue
		}
		name.WriteString(text[:end])
		text = text[end+1:]
		if !strings.HasPrefix(text, "=") {
			break
		}
		name.WriteByte('=')
		text = text[1:]
	}
	key = strings.ToLower(strings.Trim(name.String(), asciiSpace))
	if key == "" {
		return "", "", errors.New("a key is empty")
	}
	return key, text, nil
}

func cutValue(text string) (value, rest string, err error) {
	switch {
	case text == "":
		return "", "", nil
	case text[0] == '\'' || text[0] == '"':
		value, rest, err = cutQuoted(text[1:], text[:1])
	case text[0] == '{':
		var closed bool
		if value, rest, closed = strings.Cut(text[1:], "}"); !closed {
			err = errors.New("a brace is not closed")
		}
	default:
		value, rest, _ = strings.Cut(text, ";")
		return strings.TrimRight(value, asciiSpace), rest, nil
	}
	if err != nil {
		return "", "", err
	}
	rest = strings.TrimLeft(rest, asciiSpace)
	if rest != "" && rest[0] != ';' {
		return "", "", errors.New("there is text after a quoted value; double a quote that belongs to it")
	}
	return value, rest, nil
}

func cutQuoted(text, quote string) (value, rest string, err error) {
	var content strings.Builder
	for {
		part, rest, closed := strings.Cut(text, quote)
		if !closed {
			return "", "", errors.New("a quote is not closed")
		}
		content.WriteString(part)
		if !strings.HasPrefix(rest, quote) {
			return content.String(), rest, nil
		}
		content.WriteString(quote)
		text = rest[1:]
	}
}

// first returns the value of the first key that is present.
func (c connectionString) first(keys ...string) string {
	for _, key := range keys {
		if value, ok := c[key]; ok {
			return value
		}
	}
	return ""
}
