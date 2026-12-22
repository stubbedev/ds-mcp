package result

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
)

const (
	maxStoredResults = 16
	maxStoredBytes   = 8 << 20
	storedIDBytes    = 6

	defaultPageItems = 1000

	valueKey   = "value"
	offsetKey  = "offset"
	lengthKey  = "length"
	totalKey   = "total"
	HasMoreKey = "has_more"
)

type Store struct {
	mu      sync.Mutex
	results []storedResult
	bytes   int
}

type storedResult struct {
	id    string
	value jsontext.Value
}

func NewStore() *Store { return new(Store) }

func (s *Store) insert(value jsontext.Value) string {
	if s == nil || len(value) > maxStoredBytes {
		return ""
	}
	random := make([]byte, storedIDBytes)
	_, _ = rand.Read(random)
	added := storedResult{id: hex.EncodeToString(random), value: bytes.Clone(value)}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.results = append(s.results, added)
	s.bytes += len(added.value)
	evicted := 0
	for s.bytes > maxStoredBytes || len(s.results)-evicted > maxStoredResults {
		s.bytes -= len(s.results[evicted].value)
		evicted++
	}
	s.results = slices.Delete(s.results, 0, evicted)
	return added.id
}

func (s *Store) get(id string) (jsontext.Value, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.results {
		if r.id == id {
			return r.value, nil
		}
	}
	return nil, fmt.Errorf("unknown or evicted result id %q; re-run the query that produced it", id)
}

// Page cuts oversized values inside a page with markers that point into the
// stored result, so paging never evicts the result being paged.
func (s *Store) Page(args ReadMoreArgs) (jsontext.Value, error) {
	stored, err := s.get(args.ID)
	if err != nil {
		return nil, err
	}
	dec := jsontext.NewDecoder(bytes.NewBuffer(stored), jsontext.AllowDuplicateNames(true))
	if err := descend(dec, args.Pointer); err != nil {
		return nil, pointerError(args.Pointer, err)
	}
	e := New(nil)
	defer e.Release()
	e.origin = origin{pointer: args.Pointer, depth: 1}
	e.BeginObject()
	e.Key(valueKey)
	if err := e.page(dec, args); err != nil {
		return nil, pointerError(args.Pointer, err)
	}
	e.EndObject()
	if err := e.complete(); err != nil {
		return nil, err
	}
	page, err := e.splice(args.ID)
	return bytes.Clone(page), err
}

func pointerError(pointer jsontext.Pointer, err error) error {
	return fmt.Errorf("pointer %q: %w", pointer, err)
}

func descend(dec *jsontext.Decoder, pointer jsontext.Pointer) error {
	if !pointer.IsValid() {
		return errors.New("not a JSON Pointer; it must be empty or start with \"/\"")
	}
	for token := range pointer.Tokens() {
		if err := step(dec, token); err != nil {
			return err
		}
	}
	return nil
}

func step(dec *jsontext.Decoder, token string) error {
	switch dec.PeekKind() {
	case jsontext.KindBeginObject:
		return stepToKey(dec, token)
	case jsontext.KindBeginArray:
		return stepToIndex(dec, token)
	default:
		return errors.New("cannot descend into a scalar")
	}
}

func stepToKey(dec *jsontext.Decoder, key string) error {
	if _, err := enter(dec); err != nil {
		return err
	}
	for {
		name, err := dec.ReadToken()
		switch {
		case err != nil:
			return err
		case name.Kind() == jsontext.KindEndObject:
			return fmt.Errorf("no key %q at this level", key)
		case name.String() == key:
			return nil
		}
		if err := dec.SkipValue(); err != nil {
			return err
		}
	}
}

func stepToIndex(dec *jsontext.Decoder, token string) error {
	index, err := strconv.ParseUint(token, 10, 0)
	if errors.Is(err, strconv.ErrSyntax) {
		return fmt.Errorf("%q is not an array index", token)
	}
	if _, err := enter(dec); err != nil {
		return err
	}
	for ; dec.PeekKind() != jsontext.KindEndArray; index-- {
		if index == 0 {
			return nil
		}
		if err := dec.SkipValue(); err != nil {
			return err
		}
	}
	return fmt.Errorf("index %s out of bounds", token)
}

func (e *Encoder) page(dec *jsontext.Decoder, args ReadMoreArgs) error {
	switch dec.PeekKind() {
	case jsontext.KindString:
		return e.pageChars(dec, args)
	case jsontext.KindBeginArray:
		return e.pageItems(dec, args)
	default:
		value, err := dec.ReadValue()
		return cmp.Or(err, e.JSON(value))
	}
}

func (e *Encoder) pageChars(dec *jsontext.Decoder, args ReadMoreArgs) error {
	quoted, err := dec.ReadValue()
	if err != nil {
		return err
	}
	encoded := quoted[1 : len(quoted)-1]
	length := pageLength(args.Length, MaxCellChars, MaxCellChars)
	from := skipChars(encoded, args.Offset)
	to := from + skipChars(encoded[from:], length)
	if err := e.JSON(slices.Concat([]byte{'"'}, encoded[from:to], []byte{'"'})); err != nil {
		return err
	}
	before, taken := countChars(encoded[:from]), countChars(encoded[from:to])
	e.window(before, taken, before+taken+countChars(encoded[to:]))
	return nil
}

func (e *Encoder) pageItems(dec *jsontext.Decoder, args ReadMoreArgs) error {
	if _, err := enter(dec); err != nil {
		return err
	}
	length := pageLength(args.Length, defaultPageItems, MaxArrayItems)
	e.origin.offset = args.Offset
	e.BeginArray()
	var total, taken uint
	err := untilClosed(dec, jsontext.KindEndArray, func() error {
		total++
		if total <= args.Offset || taken == length {
			return dec.SkipValue()
		}
		taken++
		item, err := dec.ReadValue()
		return cmp.Or(err, e.JSON(item))
	})
	if err != nil {
		return err
	}
	e.EndArray()
	e.window(min(args.Offset, total), taken, total)
	return nil
}

func pageLength(requested *uint, fallback, limit uint) uint {
	if requested == nil {
		return fallback
	}
	return min(max(*requested, 1), limit)
}

func (e *Encoder) window(offset, length, total uint) {
	e.Key(offsetKey)
	e.Uint(uint64(offset))
	e.Key(lengthKey)
	e.Uint(uint64(length))
	e.Key(totalKey)
	e.Uint(uint64(total))
	e.Key(HasMoreKey)
	e.Bool(offset+length < total)
}
