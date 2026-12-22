package clickhouse

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
	"github.com/stubbedev/ds-mcp/internal/source/web"
)

const (
	metaMember      = "meta"
	dataMember      = "data"
	exceptionMember = "exception"

	exceptionStart = "Code: "
	exceptionName  = "DB::Exception"
	maxTailBytes   = 16 << 10

	narrower = "LIMIT or fewer columns"
)

// rows reads a JSONCompact document as it arrives. An error after the first
// rows comes with the status 200, either as a member of the document or as
// text that breaks it off.
type rows struct {
	body    io.Reader
	doc     *jsontext.Decoder
	columns []string
	row     []byte
	err     error
}

func openRows(resp *http.Response) (*rows, error) {
	if format := resp.Header.Get(headerFormat); format != "" && format != formatRows {
		return nil, fmt.Errorf("the query asks for the format %s; leave out its FORMAT clause", format)
	}
	body := web.Capped(resp.Body, narrower)
	// A Map may repeat a key.
	r := &rows{body: body, doc: jsontext.NewDecoder(body, jsontext.AllowDuplicateNames(true))}
	if err := r.readHead(); err != nil {
		return nil, r.explain(err)
	}
	return r, nil
}

func (r *rows) readHead() error {
	if err := r.expect(jsontext.KindBeginObject); err != nil {
		return err
	}
	for {
		found, err := r.member()
		if err != nil {
			return err
		}
		switch found {
		case "":
			return errors.New("the response has no rows")
		case dataMember:
			return r.expect(jsontext.KindBeginArray)
		case metaMember:
			var columns []struct {
				Name string `json:"name"`
			}
			if err := json.UnmarshalDecode(r.doc, &columns); err != nil {
				return err
			}
			r.columns = make([]string, len(columns))
			for i, column := range columns {
				r.columns[i] = column.Name
			}
		}
	}
}

func (r *rows) expect(kind jsontext.Kind) error {
	token, err := r.doc.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != kind {
		return fmt.Errorf("the response has %s where %s belongs", token.Kind(), kind)
	}
	return nil
}

// member returns the name of the next member that is not skipped, or nothing
// at the end of the document.
func (r *rows) member() (string, error) {
	for {
		token, err := r.doc.ReadToken()
		if err != nil {
			return "", err
		}
		if token.Kind() == jsontext.KindEndObject {
			return "", nil
		}
		switch name := token.String(); name {
		case metaMember, dataMember:
			return name, nil
		case exceptionMember:
			message, err := r.doc.ReadToken()
			if err != nil {
				return "", err
			}
			return "", errors.New(message.String())
		}
		if err := r.doc.SkipValue(); err != nil {
			return "", err
		}
	}
}

func (r *rows) Columns() []string { return r.columns }

func (r *rows) Next() bool {
	if r.doc.PeekKind() == jsontext.KindEndArray {
		r.err = r.readTail()
		return false
	}
	row, err := r.doc.ReadValue()
	if err != nil {
		r.err = r.explain(err)
		return false
	}
	r.row = quoteWideNumbers(r.row[:0], row)
	return true
}

func (r *rows) readTail() error {
	if err := r.expect(jsontext.KindEndArray); err != nil {
		return r.explain(err)
	}
	if _, err := r.member(); err != nil {
		return r.explain(err)
	}
	return nil
}

func (r *rows) Err() error { return r.err }

func (r *rows) WriteCells(out *result.Encoder) error {
	column := 0
	return r.cells(func(cell jsontext.Value) error {
		if err := out.JSON(cell); err != nil {
			return sql.ColumnError(r.columns[column], err)
		}
		column++
		return nil
	})
}

func (r *rows) cells(visit func(jsontext.Value) error) error {
	dec := jsontext.NewDecoder(bytes.NewBuffer(r.row), jsontext.AllowDuplicateNames(true))
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	for dec.PeekKind() != jsontext.KindEndArray {
		cell, err := dec.ReadValue()
		if err != nil {
			return err
		}
		if err := visit(cell); err != nil {
			return err
		}
	}
	return nil
}

func (r *rows) Text(wanted int) string {
	var text string
	column := 0
	_ = r.cells(func(cell jsontext.Value) error {
		if column == wanted {
			text = string(cell)
			if unquoted, err := jsontext.AppendUnquote(nil, cell); err == nil {
				text = string(unquoted)
			}
		}
		column++
		return nil
	})
	return text
}

// explain prefers what the server wrote where the document breaks off. What
// precedes that place is data, which must not get into an error.
func (r *rows) explain(err error) error {
	if broken, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		unread := r.doc.UnreadBuffer()
		start := min(int(broken.ByteOffset-r.doc.InputOffset()), len(unread))
		tail := bytes.Clone(unread[max(start, 0):])
		rest, _ := io.ReadAll(io.LimitReader(r.body, maxTailBytes))
		if message, found := findException(string(append(tail, rest...))); found {
			return errors.New(message)
		}
	}
	return fmt.Errorf("read the response: %w", err)
}

func findException(text string) (string, bool) {
	name := strings.LastIndex(text, exceptionName)
	if name < 0 {
		return "", false
	}
	start := strings.LastIndex(text[:name], exceptionStart)
	if start < 0 {
		start = name
	}
	message, _, _ := strings.Cut(text[start:], "\r\n")
	return strings.TrimSpace(message), true
}

// unwrapRefusal takes the message out of the JSON document that a refusal comes in.
func unwrapRefusal(err error) error {
	refusal, ok := errors.AsType[*web.Refusal](err)
	if !ok {
		return err
	}
	var document struct {
		Exception string `json:"exception"`
	}
	if json.Unmarshal([]byte(refusal.Body), &document) != nil || document.Exception == "" {
		return err
	}
	return sql.StatementError(config.ClickHouse, errors.New(document.Exception))
}

// quoteWideNumbers makes strings of the numbers that would lose digits.
func quoteWideNumbers(dst, row []byte) []byte {
	for len(row) > 0 {
		length, isNumber := 1, false
		switch c := row[0]; {
		case c == '"':
			length = stringLength(row)
		case c == '-' || '0' <= c && c <= '9':
			isNumber = true
			if end := bytes.IndexAny(row, ",]} \t\r\n"); end >= 0 {
				length = end
			}
		}
		token := row[:length]
		row = row[length:]
		if isNumber && !sql.FitsNumber(string(token)) {
			dst = append(append(append(dst, '"'), token...), '"')
			continue
		}
		dst = append(dst, token...)
	}
	return dst
}

func stringLength(text []byte) int {
	for i := 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(text)
}
