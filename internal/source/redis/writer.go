package redis

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

const nestedErrorPrefix = "error: "

type writer struct {
	cursor
	out  *result.Encoder
	mode config.PIIMode
}

func (w *writer) value() error { return w.walk((*writer).value) }

func (w *writer) walk(child layout) error {
	f, err := w.next()
	if err != nil {
		return err
	}
	return w.write(f, child)
}

func (w *writer) write(f frame, child layout) error {
	switch f.kind {
	case kindArray, kindSet:
		return w.list(f.count, child)
	case kindMap:
		return w.object(f.count, child)
	case kindNull:
		w.out.Null()
	case kindInteger:
		n, err := strconv.ParseInt(string(f.text), 10, 64)
		if err != nil {
			return fmt.Errorf("parse a redis integer: %w", err)
		}
		w.out.Int(n)
	case kindDouble:
		return w.double(string(f.text))
	case kindBoolean:
		w.out.Bool(f.isTrue())
	case kindError, kindBulkError:
		w.out.String(nestedErrorPrefix + string(f.text))
	default:
		w.out.Bytes(f.text)
	}
	return nil
}

func (w *writer) double(text string) error {
	n, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return fmt.Errorf("parse a redis double: %w", err)
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		w.out.String(text)
		return nil
	}
	w.out.Float(n)
	return nil
}

func (w *writer) list(count int, element layout) error {
	w.out.BeginArray()
	for range count {
		if err := element(w); err != nil {
			return err
		}
	}
	w.out.EndArray()
	return nil
}

func (w *writer) object(count int, member layout) error {
	w.out.BeginObject()
	for range count {
		name, err := w.name()
		if err != nil {
			return err
		}
		w.out.Key(name)
		if err := member(w); err != nil {
			return err
		}
	}
	w.out.EndObject()
	return nil
}

func (w *writer) name() (string, error) {
	f, err := w.next()
	switch {
	case err != nil:
		return "", err
	case f.isText(), f.kind == kindInteger, f.kind == kindDouble, f.kind == kindBigNumber:
		return string(f.text), nil
	case f.kind == kindBoolean:
		return strconv.FormatBool(f.isTrue()), nil
	default:
		return "", errors.New("redis reply has a map key that is not a scalar")
	}
}

func (w *writer) drops(name string) bool {
	return w.mode == config.PIIDrop && w.out.Sensitive(name)
}

func (w *writer) isList() (bool, error) {
	f, err := w.peek()
	return f.isList(), err
}

// members writes the flat list of names and values that RESP2 sends for a map as the object RESP3 yields.
func (w *writer) members() error {
	f, err := w.next()
	if err != nil {
		return err
	}
	if f.isList() {
		return w.object(f.count/2, (*writer).value)
	}
	return w.write(f, (*writer).value)
}

func (w *writer) memberValues() error {
	f, err := w.next()
	if err != nil {
		return err
	}
	count := f.count
	if f.isList() {
		count /= 2
	}
	return w.list(count, func(w *writer) error {
		name, err := w.name()
		if err != nil {
			return err
		}
		w.out.Field(name)
		return w.value()
	})
}

// named writes values in the order of the names. A dropped value becomes null: leaving it out would
// shift the values after it to the wrong names.
func named(fields []string) layout {
	if len(fields) == 0 {
		return (*writer).value
	}
	return func(w *writer) error {
		f, err := w.next()
		if err != nil {
			return err
		}
		if !f.isList() {
			return w.writeNamed(f, fields[0])
		}
		at := 0
		return w.list(f.count, func(w *writer) error {
			f, err := w.next()
			if err != nil {
				return err
			}
			name := fields[at%len(fields)]
			at++
			return w.writeNamed(f, name)
		})
	}
}

func (w *writer) writeNamed(f frame, name string) error {
	if !w.drops(name) {
		w.out.Field(name)
		return w.write(f, (*writer).value)
	}
	w.out.Null()
	return w.skipRest(f)
}

func (w *writer) skipRest(f frame) error {
	if f.kind == kindMap {
		return w.skip(2 * f.count)
	}
	return w.skip(f.count)
}

func (w *writer) scannedPairs() error {
	f, err := w.next()
	if err != nil {
		return err
	}
	if f.count != 2 {
		return errors.New("redis scan reply is not a cursor and a list")
	}
	w.out.BeginArray()
	if err := w.value(); err != nil {
		return err
	}
	if err := w.pairs(); err != nil {
		return err
	}
	w.out.EndArray()
	return nil
}

func (w *writer) pairs() error {
	f, err := w.next()
	if err != nil {
		return err
	}
	if f.count == 0 {
		return w.write(f, (*writer).value)
	}
	nested, err := w.isList()
	if err != nil {
		return err
	}
	if nested {
		return w.list(f.count, (*writer).nestedPair)
	}
	return w.list(f.count/2, (*writer).pair)
}

func (w *writer) pair() error {
	name, err := w.name()
	if err != nil {
		return err
	}
	if w.drops(name) {
		return w.skip(1)
	}
	w.out.String(name)
	w.out.Field(name)
	return w.value()
}

func (w *writer) nestedPair() error {
	inner := w.cursor
	f, err := inner.next()
	if err != nil {
		return err
	}
	name, err := inner.peek()
	if err != nil {
		return err
	}
	if w.drops(string(name.text)) {
		return w.skip(1)
	}
	w.cursor = inner
	return w.list(f.count/2, (*writer).pair)
}

// streams redacts the entries inside a reply; every stream command nests them differently.
func (w *writer) streams() error {
	fields, isEntry, err := w.streamEntry()
	if err != nil {
		return err
	}
	if !isEntry {
		return w.walk((*writer).streams)
	}
	if _, err := w.next(); err != nil {
		return err
	}
	w.out.BeginArray()
	if err := w.value(); err != nil {
		return err
	}
	if _, err := w.next(); err != nil {
		return err
	}
	if err := w.list(fields, (*writer).pair); err != nil {
		return err
	}
	w.out.EndArray()
	return nil
}

func (w *writer) streamEntry() (fields int, isEntry bool, err error) {
	ahead := w.cursor
	outer, err := ahead.next()
	if err != nil || !outer.isList() || outer.count != 2 {
		return 0, false, err
	}
	id, err := ahead.next()
	if err != nil || !isStreamID(id) {
		return 0, false, err
	}
	list, err := ahead.next()
	if err != nil || !list.isList() || list.count%2 != 0 {
		return 0, false, err
	}
	for range list.count {
		if f, err := ahead.next(); err != nil || !f.isText() {
			return 0, false, err
		}
	}
	return list.count / 2, true, nil
}

func isStreamID(f frame) bool {
	dashes := 0
	for i, c := range f.text {
		switch {
		case '0' <= c && c <= '9':
		case c == '-' && i > 0 && i < len(f.text)-1:
			dashes++
		default:
			return false
		}
	}
	return f.isText() && dashes == 1
}

func documents(fields []string) layout {
	var document layout
	document = func(w *writer) error {
		f, err := w.next()
		if err != nil {
			return err
		}
		if f.isList() {
			return w.write(f, document)
		}
		if slices.ContainsFunc(fields, w.drops) {
			w.out.Null()
			return w.skipRest(f)
		}
		for _, name := range fields {
			w.out.Field(name)
		}
		if f.isText() {
			return w.out.JSON(f.text)
		}
		return w.write(f, (*writer).value)
	}
	return document
}
