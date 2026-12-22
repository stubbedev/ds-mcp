package rest

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source"
)

const mediaLines = "application/x-ndjson"

var methods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

type request struct {
	method string
	target target
	body   payload
	accept string
}

type payload struct {
	mediaType string
	content   []byte
}

func (r request) String() string { return r.method + " " + r.target.String() }

func parseRequest(query jsontext.Value, d dialect) (request, error) {
	var document struct {
		Method jsontext.Value `json:"method"`
		Path   jsontext.Value `json:"path"`
		Body   jsontext.Value `json:"body"`
	}
	if err := json.Unmarshal(source.Structured(query), &document, json.RejectUnknownMembers(true)); err != nil {
		return request{}, fmt.Errorf(`this source takes a request document, e.g. {"method": "GET", "path": "/idx/_search", "body": {"query": {"match_all": {}}}}: %w`, err)
	}
	method, err := parseMethod(document.Method)
	if err != nil {
		return request{}, err
	}
	path, isText := text(document.Path)
	if !isText {
		return request{}, errors.New("`path` is required, e.g. `/idx/_search`")
	}
	t, err := parseTarget(path)
	if err != nil {
		return request{}, err
	}
	if err := d.check(t); err != nil {
		return request{}, err
	}
	body, err := parseBody(document.Body, d.takesLines(t.segments))
	if err != nil {
		return request{}, err
	}
	return request{method: method, target: t, body: body}, nil
}

func parseMethod(value jsontext.Value) (string, error) {
	if value == nil {
		return http.MethodGet, nil
	}
	name, isText := text(value)
	if !isText {
		return "", errors.New("`method` must be a string (GET/POST/PUT/DELETE/...)")
	}
	method := strings.ToUpper(name)
	if !slices.Contains(methods, method) {
		return "", fmt.Errorf("unknown `method` %q; known: %s", name, strings.Join(methods, ", "))
	}
	return method, nil
}

func text(value jsontext.Value) (string, bool) {
	if value.Kind() != jsontext.KindString {
		return "", false
	}
	unquoted, err := jsontext.AppendUnquote(nil, value)
	return string(unquoted), err == nil
}

func parseBody(value jsontext.Value, takesLines bool) (payload, error) {
	if value == nil || value.Kind() == jsontext.KindNull {
		return payload{}, nil
	}
	if lines, isText := text(value); isText && takesLines {
		return payload{mediaType: mediaLines, content: append(bytes.TrimRight([]byte(lines), "\r\n"), '\n')}, nil
	}
	document := source.Structured(value)
	if document.Kind() == jsontext.KindString {
		return payload{}, errors.New("`body` must be a JSON value; only _bulk and _msearch take newline-delimited text")
	}
	return payload{mediaType: result.MediaType, content: document}, nil
}
