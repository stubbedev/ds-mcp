// Package result redacts, caps and encodes what a source returns.
package result

import (
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"unicode/utf8"
)

const (
	ColumnsKey   = "columns"
	RowsKey      = "rows"
	RowCountKey  = "row_count"
	TruncatedKey = "truncated"

	nullLiteral = "null"
	manyValues  = "more than one top-level value"

	maxPooledBytes = 1 << 20
	maxPooledItems = 1 << 10
)

type Encoder struct {
	redactor Redactor
	tables   []string
	actions  map[string]Action

	buf     []byte
	capped  []byte
	scratch []byte
	key     []byte
	stack   []frame
	hits    []Action
	cuts    []cut
	origin  origin
	input   jsonInput

	next         Action
	expectsValue bool
	named        bool
	rootOpened   bool
	err          error
}

type container uint8

const tableName = "table"

const (
	object container = iota
	array
	rowList
	row
)

func (c container) String() string {
	return [...]string{object: "object", array: "array", rowList: tableName, row: "row"}[c]
}

func (c container) brackets() (opening, closing byte) {
	if c == object {
		return '{', '}'
	}
	return '[', ']'
}

type slot struct {
	action   Action
	start    int
	verbatim bool
	uncut    bool
}

type frame struct {
	slot
	container container
	written   uint
	cells     int
	nameStart int
	nameEnd   int
	tail      int
	hits      []Action
}

var encoders = sync.Pool{New: func() any { return new(Encoder) }}

func New(r Redactor) *Encoder {
	e, ok := encoders.Get().(*Encoder)
	if !ok {
		panic("result: encoder pool holds a foreign type")
	}
	e.redactor = r
	return e
}

// Release invalidates the value Finish returned: both share the pooled buffer.
func (e *Encoder) Release() {
	actions := e.actions
	if len(actions) > maxPooledItems {
		actions = nil
	}
	clear(actions)
	e.input.release()
	*e = Encoder{
		actions: actions,
		buf:     reusable(e.buf, maxPooledBytes),
		capped:  reusable(e.capped, maxPooledBytes),
		scratch: reusable(e.scratch, maxPooledBytes),
		key:     reusable(e.key, maxPooledBytes),
		stack:   reusable(e.stack, maxPooledItems),
		hits:    reusable(e.hits, maxPooledItems),
		cuts:    reusable(e.cuts, maxPooledItems),
		input:   e.input,
	}
	encoders.Put(e)
}

func reusable[T any](s []T, limit int) []T {
	if cap(s) > limit {
		return nil
	}
	clear(s[:cap(s)])
	return s[:0]
}

func (e *Encoder) SetTables(names ...string) {
	e.tables = names
	clear(e.actions)
}

func (e *Encoder) Redacts() bool { return e.redactor != nil }

func (e *Encoder) Sensitive(name string) bool { return e.action(name) != Keep }

func (e *Encoder) action[T string | []byte](name T) Action {
	if e.redactor == nil {
		return Keep
	}
	action, known := e.actions[string(name)]
	if !known {
		if e.actions == nil {
			e.actions = make(map[string]Action)
		}
		action = e.redactor.Column(e.tables, string(name))
		e.actions[string(name)] = action
	}
	return action
}

func (e *Encoder) BeginObject() { e.open(object) }
func (e *Encoder) EndObject()   { e.close(object) }
func (e *Encoder) BeginArray()  { e.open(array) }
func (e *Encoder) EndArray()    { e.close(array) }

func (e *Encoder) Key(name string) {
	name = printable(name)
	e.name(name, e.action(name))
}

func (e *Encoder) name[T string | []byte](name T, action Action) {
	switch {
	case e.err != nil:
		return
	case len(e.stack) == 0 || e.top().container != object:
		e.fail("key written outside an object")
		return
	case e.expectsValue:
		e.fail("key written where a value was expected")
		return
	}
	e.named = true
	e.key = e.quote(e.key[:0], name)
	e.expectsValue = true
	e.next = action
}

func (e *Encoder) Field(name string) {
	e.expectsValue = true
	e.next = max(e.next, e.action(printable(name)))
}

func (e *Encoder) Null() {
	s := e.begin()
	if s.action == Mask {
		s.action = Keep
	}
	e.buf = append(e.buf, nullLiteral...)
	e.end(s)
}

func (e *Encoder) Bool(v bool) {
	s := e.begin()
	e.buf = strconv.AppendBool(e.buf, v)
	e.end(s)
}

func (e *Encoder) Int(v int64) {
	s := e.begin()
	e.buf = strconv.AppendInt(e.buf, v, 10)
	e.end(s)
}

func (e *Encoder) Uint(v uint64) {
	s := e.begin()
	e.buf = strconv.AppendUint(e.buf, v, 10)
	e.end(s)
}

func (e *Encoder) Float(v float64) {
	if !finite(v) {
		e.fail("number is not finite: " + strconv.FormatFloat(v, 'g', -1, 64))
		return
	}
	s := e.begin()
	e.buf = appendFloat(e.buf, v)
	e.end(s)
}

func (e *Encoder) Number(text string) {
	e.scratch = append(e.scratch[:0], text...)
	if !isNumber(e.scratch) {
		e.fail("text is not a JSON number")
		return
	}
	e.number(e.scratch)
}

func (e *Encoder) number(literal []byte) {
	s := e.begin()
	e.buf = appendNumber(e.buf, literal)
	e.end(s)
}

func (e *Encoder) String(v string) { e.text(printable(v)) }

func (e *Encoder) Bytes(v []byte) {
	if !utf8.Valid(v) {
		e.text(hexDump(v))
		return
	}
	e.text(v)
}

func printable(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return hexDump([]byte(s))
}

func hexDump(v []byte) string { return "0x" + hex.EncodeToString(v) }

func (e *Encoder) text[T string | []byte](text T) {
	s := e.begin()
	switch {
	case s.action != Keep:
		e.buf = append(e.buf, text...)
	case s.verbatim || e.redactor == nil:
		e.buf = e.quote(e.buf, text)
		e.markLongText(s, text)
	default:
		plain := string(text)
		if masked, changed := e.redactor.Text(plain); changed {
			plain = masked
		}
		e.buf = e.quote(e.buf, plain)
		e.markLongText(s, plain)
	}
	e.end(s)
}

func (e *Encoder) quote[T string | []byte](dst []byte, text T) []byte {
	dst, err := jsontext.AppendQuote(dst, text)
	if err != nil {
		e.fail("text is not UTF-8")
	}
	return dst
}

func (e *Encoder) BeginTable(columns []string) {
	e.open(object)
	if e.err != nil {
		return
	}
	first := len(e.hits)
	for _, name := range columns {
		e.hits = append(e.hits, e.columnAction(printable(name)))
	}
	hits := e.hits[first:]
	e.openColumns()
	for i, name := range columns {
		if hits[i] != Drop {
			e.String(name)
		}
	}
	e.close(array)
	e.openRows(hits)
}

func (e *Encoder) columnAction(name string) Action {
	if e.top().verbatim {
		return Keep
	}
	return e.action(name)
}

func (e *Encoder) openColumns() {
	e.name(ColumnsKey, Keep)
	e.open(array)
	if e.err == nil {
		e.top().verbatim = true
	}
}

func (e *Encoder) openRows(hits []Action) {
	e.name(RowsKey, Keep)
	e.open(rowList)
	if e.err == nil {
		e.top().hits = hits
	}
}

func (e *Encoder) BeginRow() {
	if e.err != nil {
		return
	}
	if len(e.stack) == 0 || e.top().container != rowList {
		e.fail("row begun outside a table")
		return
	}
	hits := e.top().hits
	e.open(row)
	e.top().hits = hits
}

func (e *Encoder) EndRow() {
	if e.err != nil {
		return
	}
	if len(e.stack) > 0 && e.top().container == row && e.top().cells != len(e.top().hits) {
		e.fail(fmt.Sprintf("row has %d cells for %d columns", e.top().cells, len(e.top().hits)))
		return
	}
	e.close(row)
}

func (e *Encoder) EndTable(truncated bool) {
	if e.err != nil {
		return
	}
	if len(e.stack) == 0 || e.top().container != rowList {
		e.fail("table ended while it is not the innermost open value")
		return
	}
	count, columns := e.top().written, len(e.top().hits)
	e.close(rowList)
	e.hits = e.hits[:len(e.hits)-columns]
	e.name(RowCountKey, Keep)
	e.Uint(uint64(count))
	e.name(TruncatedKey, Keep)
	e.Bool(truncated)
	e.close(object)
}

// Finish returns a value that is only valid until Release.
func (e *Encoder) Finish(store *Store) (jsontext.Value, error) {
	if err := e.complete(); err != nil {
		return nil, err
	}
	if len(e.cuts) == 0 {
		return e.buf, nil
	}
	return e.splice(store.insert(e.buf))
}

func (e *Encoder) complete() error {
	switch {
	case e.err != nil:
	case len(e.stack) > 0:
		e.fail(e.top().container.String() + " is not closed")
	case !e.rootOpened:
		e.fail("no value was written")
	case e.expectsValue:
		e.fail("field name has no value")
	}
	return e.err
}

func (e *Encoder) fail(problem string) {
	if e.err == nil {
		e.err = errors.New("encode result: " + problem)
	}
}

func (e *Encoder) top() *frame { return &e.stack[len(e.stack)-1] }

func (e *Encoder) begin() slot {
	discarded := slot{action: Drop, start: len(e.buf), verbatim: true, uncut: true}
	if e.err != nil {
		return discarded
	}
	action := e.next
	named := e.named
	e.next, e.expectsValue, e.named = Keep, false, false

	if len(e.stack) == 0 {
		if e.rootOpened {
			e.fail(manyValues)
			return discarded
		}
		e.rootOpened = true
		return slot{action: action, start: len(e.buf), verbatim: action != Keep, uncut: action != Keep}
	}

	f := e.top()
	if f.container == object && !named {
		e.fail("object member has no key")
		return discarded
	}
	if f.container == row {
		if f.cells < len(f.hits) {
			action = max(action, f.hits[f.cells])
		}
		f.cells++
	}
	if f.verbatim {
		action = Keep
	}
	if action == Drop {
		return discarded
	}
	if f.container != object && f.written == MaxArrayItems {
		f.tail = len(e.buf)
	}
	if f.written > 0 {
		e.buf = append(e.buf, ',')
	}
	if f.container == object {
		f.nameStart = len(e.buf)
		e.buf = append(e.buf, e.key...)
		f.nameEnd = len(e.buf)
		e.buf = append(e.buf, ':')
	}
	f.written++
	return slot{
		action:   action,
		start:    len(e.buf),
		verbatim: f.verbatim || action != Keep,
		uncut:    f.uncut || action != Keep || f.overflowing(),
	}
}

func (f *frame) overflowing() bool { return f.container != object && f.written > MaxArrayItems }

func (e *Encoder) end(s slot) {
	switch s.action {
	case Keep:
	case Mask:
		masked := e.redactor.Mask(e.buf[s.start:])
		e.buf = e.quote(e.buf[:s.start], masked)
	case Drop:
		e.buf = e.buf[:s.start]
		if len(e.stack) == 0 {
			e.buf = append(e.buf, nullLiteral...)
		}
	}
}

func (e *Encoder) open(c container) {
	s := e.begin()
	if e.err != nil {
		return
	}
	opening, _ := c.brackets()
	e.buf = append(e.buf, opening)
	e.stack = append(e.stack, frame{slot: s, container: c})
}

func (e *Encoder) close(c container) {
	switch {
	case e.err != nil:
		return
	case len(e.stack) == 0 || e.top().container != c:
		e.fail(c.String() + " ended while it is not the innermost open value")
		return
	case e.expectsValue:
		e.fail("key or field name has no value")
		return
	}
	f := *e.top()
	e.stack = e.stack[:len(e.stack)-1]
	if f.overflowing() && !f.uncut {
		e.cuts = append(e.cuts, cut{
			unit:    items,
			from:    f.tail,
			to:      len(e.buf),
			total:   f.written - MaxArrayItems,
			offset:  MaxArrayItems,
			pointer: e.pointer(),
		})
	}
	_, closing := c.brackets()
	e.buf = append(e.buf, closing)
	e.end(f.slot)
}
