package result

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
)

const (
	MediaType = "application/json"

	columnNameKey = "name"
)

type jsonInput struct {
	buffer  bytes.Buffer
	decoder *jsontext.Decoder
	tables  []tableSpan
}

type tableSpan struct {
	start   int64
	columns jsontext.Value
}

func (in *jsonInput) reset(raw jsontext.Value) *jsontext.Decoder {
	in.buffer = *bytes.NewBuffer(raw)
	if in.decoder == nil {
		in.decoder = jsontext.NewDecoder(&in.buffer)
	} else {
		in.decoder.Reset(&in.buffer)
	}
	return in.decoder
}

func (in *jsonInput) release() {
	in.reset(nil)
	in.tables = reusable(in.tables, maxPooledItems)
}

func (in *jsonInput) table(start int64) (jsontext.Value, bool) {
	i, found := slices.BinarySearchFunc(in.tables, start, func(t tableSpan, start int64) int {
		return cmp.Compare(t.start, start)
	})
	if !found {
		return nil, false
	}
	return in.tables[i].columns, true
}

func (e *Encoder) JSON(raw jsontext.Value) error {
	if e.err != nil {
		return e.err
	}
	err := e.scan(raw)
	if errors.Is(err, jsontext.ErrDuplicateName) {
		if raw, err = lastMembers(raw); err == nil {
			err = e.scan(raw)
		}
	}
	if err != nil {
		return fmt.Errorf("parse JSON value: %w", err)
	}
	return e.walk(e.input.reset(raw))
}

func (e *Encoder) scan(raw jsontext.Value) error {
	e.input.tables = e.input.tables[:0]
	dec := e.input.reset(raw)
	scan := e.scanValue
	if e.redactor == nil {
		scan = func(*jsontext.Decoder, jsontext.Value) error { return dec.SkipValue() }
	}
	if err := scan(dec, raw); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return cmp.Or(err, errors.New(manyValues))
	}
	slices.SortFunc(e.input.tables, func(a, b tableSpan) int { return cmp.Compare(a.start, b.start) })
	return nil
}

func (e *Encoder) scanValue(dec *jsontext.Decoder, raw jsontext.Value) error {
	switch dec.PeekKind() {
	case jsontext.KindBeginArray:
		if _, err := enter(dec); err != nil {
			return err
		}
		return untilClosed(dec, jsontext.KindEndArray, func() error { return e.scanValue(dec, raw) })
	case jsontext.KindBeginObject:
		return e.scanObject(dec, raw)
	default:
		return dec.SkipValue()
	}
}

func (e *Encoder) scanObject(dec *jsontext.Decoder, raw jsontext.Value) error {
	start, err := enter(dec)
	if err != nil {
		return err
	}
	var columns jsontext.Value
	hasRows := false
	err = untilClosed(dec, jsontext.KindEndObject, func() error {
		name, err := e.memberName(dec)
		if err != nil {
			return err
		}
		isColumns, isRows := string(name) == ColumnsKey, string(name) == RowsKey
		isArray := dec.PeekKind() == jsontext.KindBeginArray
		from := dec.InputOffset()
		if err := e.scanValue(dec, raw); err != nil {
			return err
		}
		if isColumns && isArray {
			value := raw[from:dec.InputOffset()]
			columns = value[bytes.IndexByte(value, '['):]
		}
		hasRows = hasRows || (isRows && isArray)
		return nil
	})
	if columns != nil && hasRows {
		e.input.tables = append(e.input.tables, tableSpan{start: start, columns: columns})
	}
	return err
}

func enter(dec *jsontext.Decoder) (start int64, err error) {
	_, err = dec.ReadToken()
	return dec.InputOffset() - 1, err
}

func untilClosed(dec *jsontext.Decoder, closing jsontext.Kind, visit func() error) error {
	for dec.PeekKind() != closing {
		if err := visit(); err != nil {
			return err
		}
	}
	_, err := dec.ReadToken()
	return err
}

func (e *Encoder) memberName(dec *jsontext.Decoder) ([]byte, error) {
	quoted, err := dec.ReadValue()
	if err != nil {
		return nil, err
	}
	e.scratch, err = jsontext.AppendUnquote(e.scratch[:0], quoted)
	return e.scratch, err
}

func (e *Encoder) walk(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case jsontext.KindBeginObject:
		return e.walkObject(dec)
	case jsontext.KindBeginArray:
		return e.walkArray(dec)
	default:
		return e.walkScalar(dec)
	}
}

func (e *Encoder) walkScalar(dec *jsontext.Decoder) error {
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	switch raw.Kind() {
	case jsontext.KindString:
		if e.scratch, err = jsontext.AppendUnquote(e.scratch[:0], raw); err != nil {
			return err
		}
		e.text(e.scratch)
	case jsontext.KindNumber:
		e.number(raw)
	case jsontext.KindNull:
		e.Null()
	default:
		e.Bool(raw.Kind() == jsontext.KindTrue)
	}
	return e.err
}

func (e *Encoder) walkArray(dec *jsontext.Decoder) error {
	if _, err := enter(dec); err != nil {
		return err
	}
	e.BeginArray()
	if err := untilClosed(dec, jsontext.KindEndArray, func() error { return e.walk(dec) }); err != nil {
		return err
	}
	e.EndArray()
	return e.err
}

func (e *Encoder) walkObject(dec *jsontext.Decoder) error {
	start, err := enter(dec)
	if err != nil {
		return err
	}
	e.BeginObject()
	if e.err != nil {
		return e.err
	}
	if columns, isTable := e.input.table(start); isTable {
		err = e.walkTable(dec, columns)
	} else {
		err = untilClosed(dec, jsontext.KindEndObject, func() error {
			name, err := e.memberName(dec)
			if err != nil {
				return err
			}
			return e.walkMember(dec, name)
		})
	}
	if err != nil {
		return err
	}
	e.EndObject()
	return e.err
}

func (e *Encoder) walkMember(dec *jsontext.Decoder, name []byte) error {
	e.name(name, e.action(name))
	return e.walk(dec)
}

func (e *Encoder) walkTable(dec *jsontext.Decoder, columns jsontext.Value) error {
	first := len(e.hits)
	if err := e.pushColumns(columns); err != nil {
		return err
	}
	hits := e.hits[first:]
	err := untilClosed(dec, jsontext.KindEndObject, func() error {
		name, err := e.memberName(dec)
		if err != nil {
			return err
		}
		switch string(name) {
		case ColumnsKey:
			return e.walkColumns(dec, hits)
		case RowsKey:
			return e.walkRows(dec, hits)
		default:
			return e.walkMember(dec, name)
		}
	})
	e.hits = e.hits[:first]
	return err
}

func (e *Encoder) pushColumns(columns jsontext.Value) error {
	dec := jsontext.NewDecoder(bytes.NewBuffer(columns))
	if _, err := enter(dec); err != nil {
		return err
	}
	return untilClosed(dec, jsontext.KindEndArray, func() error {
		column, err := dec.ReadValue()
		if err != nil {
			return err
		}
		name, named, err := columnName(column)
		if err != nil {
			return err
		}
		action := Keep
		if named {
			action = e.columnAction(name)
		}
		e.hits = append(e.hits, action)
		return nil
	})
}

func columnName(column jsontext.Value) (name string, named bool, err error) {
	dec := jsontext.NewDecoder(bytes.NewBuffer(column))
	if column.Kind() == jsontext.KindBeginObject {
		if _, err := enter(dec); err != nil {
			return "", false, err
		}
		for {
			key, err := dec.ReadToken()
			if err != nil || key.Kind() == jsontext.KindEndObject {
				return "", false, err
			}
			if key.String() == columnNameKey {
				break
			}
			if err := dec.SkipValue(); err != nil {
				return "", false, err
			}
		}
	}
	if dec.PeekKind() != jsontext.KindString {
		return "", false, nil
	}
	token, err := dec.ReadToken()
	if err != nil {
		return "", false, err
	}
	return token.String(), true, nil
}

func (e *Encoder) walkColumns(dec *jsontext.Decoder, hits []Action) error {
	if _, err := enter(dec); err != nil {
		return err
	}
	e.openColumns()
	at := 0
	err := untilClosed(dec, jsontext.KindEndArray, func() error {
		dropped := hits[at] == Drop
		at++
		if dropped {
			return dec.SkipValue()
		}
		return e.walk(dec)
	})
	if err != nil {
		return err
	}
	e.close(array)
	return e.err
}

func (e *Encoder) walkRows(dec *jsontext.Decoder, hits []Action) error {
	if _, err := enter(dec); err != nil {
		return err
	}
	e.openRows(hits)
	if err := untilClosed(dec, jsontext.KindEndArray, func() error { return e.walkRow(dec) }); err != nil {
		return err
	}
	e.close(rowList)
	return e.err
}

func (e *Encoder) walkRow(dec *jsontext.Decoder) error {
	if dec.PeekKind() != jsontext.KindBeginArray {
		return e.walk(dec)
	}
	if _, err := enter(dec); err != nil {
		return err
	}
	e.BeginRow()
	if err := untilClosed(dec, jsontext.KindEndArray, func() error { return e.walk(dec) }); err != nil {
		return err
	}
	e.close(row)
	return e.err
}

type jsonMember struct {
	name  jsontext.Value
	value jsontext.Value
}

// lastMembers resolves repeated keys the way serde_json does: last value, first position.
func lastMembers(raw jsontext.Value) (jsontext.Value, error) {
	return appendLastMembers(nil, jsontext.NewDecoder(bytes.NewBuffer(raw), jsontext.AllowDuplicateNames(true)))
}

func appendLastMembers(dst []byte, dec *jsontext.Decoder) (jsontext.Value, error) {
	switch dec.PeekKind() {
	case jsontext.KindBeginArray:
		if _, err := enter(dec); err != nil {
			return nil, err
		}
		dst = append(dst, '[')
		separator := ""
		err := untilClosed(dec, jsontext.KindEndArray, func() (err error) {
			dst, err = appendLastMembers(append(dst, separator...), dec)
			separator = ","
			return err
		})
		return append(dst, ']'), err
	case jsontext.KindBeginObject:
		if _, err := enter(dec); err != nil {
			return nil, err
		}
		members, err := readMembers(dec)
		dst = append(dst, '{')
		for i, m := range members {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = append(append(append(dst, m.name...), ':'), m.value...)
		}
		return append(dst, '}'), err
	default:
		value, err := dec.ReadValue()
		return append(dst, value...), err
	}
}

func readMembers(dec *jsontext.Decoder) ([]jsonMember, error) {
	var members []jsonMember
	positions := map[string]int{}
	err := untilClosed(dec, jsontext.KindEndObject, func() error {
		token, err := dec.ReadToken()
		if err != nil {
			return err
		}
		name := token.String()
		value, err := appendLastMembers(nil, dec)
		if err != nil {
			return err
		}
		if at, repeated := positions[name]; repeated {
			members[at].value = value
			return nil
		}
		quoted, err := jsontext.AppendQuote(nil, name)
		positions[name] = len(members)
		members = append(members, jsonMember{name: quoted, value: value})
		return err
	})
	return members, err
}
