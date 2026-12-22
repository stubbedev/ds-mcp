package postgres

import (
	"bytes"
	"errors"

	"github.com/stubbedev/ds-mcp/internal/result"
)

const nullElement = "NULL"

var errArray = errors.New("the server sent a malformed array")

type arrayReader struct {
	rest      []byte
	out       *result.Encoder
	element   typeWriter
	delimiter byte
}

func arrayWriter(element typeWriter, delimiter byte) typeWriter {
	return func(out *result.Encoder, text []byte) error {
		if text[0] == '[' {
			_, text, _ = bytes.Cut(text, []byte("="))
		}
		reader := arrayReader{rest: text, out: out, element: element, delimiter: delimiter}
		if err := reader.list(); err != nil {
			return err
		}
		if len(reader.rest) > 0 {
			return errArray
		}
		return nil
	}
}

func (a *arrayReader) take(c byte) bool {
	if len(a.rest) == 0 || a.rest[0] != c {
		return false
	}
	a.rest = a.rest[1:]
	return true
}

func (a *arrayReader) list() error {
	if !a.take('{') {
		return errArray
	}
	a.out.BeginArray()
	defer a.out.EndArray()
	if a.take('}') {
		return nil
	}
	for {
		if err := a.item(); err != nil {
			return err
		}
		if a.take('}') {
			return nil
		}
		if !a.take(a.delimiter) {
			return errArray
		}
	}
}

func (a *arrayReader) item() error {
	if len(a.rest) == 0 {
		return errArray
	}
	switch a.rest[0] {
	case '{':
		return a.list()
	case '"':
		return a.quoted()
	}
	end := bytes.IndexAny(a.rest, string([]byte{a.delimiter, '}'}))
	if end <= 0 {
		return errArray
	}
	text := a.rest[:end]
	a.rest = a.rest[end:]
	if string(text) == nullElement {
		a.out.Null()
		return nil
	}
	return a.element(a.out, text)
}

// quoted unescapes in place; the text only gets shorter.
func (a *arrayReader) quoted() error {
	text := a.rest[1:1]
	for i := 1; i < len(a.rest); i++ {
		switch a.rest[i] {
		case '"':
			a.rest = a.rest[i+1:]
			if len(text) == 0 {
				a.out.String("")
				return nil
			}
			return a.element(a.out, text)
		case '\\':
			i++
			if i == len(a.rest) {
				return errArray
			}
		}
		text = append(text, a.rest[i])
	}
	return errArray
}
