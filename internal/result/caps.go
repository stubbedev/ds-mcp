package result

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"unicode/utf8"
)

const (
	MaxCellChars  = 4096
	MaxArrayItems = 5000

	cellPrefixChars = 512

	ReadMoreTool = "read_more"
)

type ReadMoreArgs struct {
	ID      string           `json:"id" jsonschema:"Result id from the marker in a truncated result."`
	Pointer jsontext.Pointer `json:"pointer,omitzero" jsonschema:"JSON Pointer (RFC 6901) to the truncated string or array, copied from the marker. Omit for the result root."`
	Offset  uint             `json:"offset,omitzero" jsonschema:"Where to continue reading: characters into a string, items into an array."`
	Length  *uint            `json:"length,omitzero" jsonschema:"How much to read in this call, in characters or items. Omit for the default page."`
}

type unit string

const (
	chars unit = "chars"
	items unit = "items"
)

type cut struct {
	unit    unit
	from    int
	to      int
	total   uint
	offset  uint
	pointer jsontext.Pointer
}

// origin locates the encoded value inside a stored result when a page is encoded.
type origin struct {
	pointer jsontext.Pointer
	offset  uint
	depth   int
}

func (e *Encoder) pointer() jsontext.Pointer {
	pointer := e.origin.pointer
	for i, f := range e.stack {
		if i < e.origin.depth {
			continue
		}
		if f.container == object {
			name, err := jsontext.AppendUnquote(nil, e.buf[f.nameStart:f.nameEnd])
			if err != nil {
				e.fail("key cannot be unquoted: " + err.Error())
			}
			pointer = pointer.AppendToken(string(name))
			continue
		}
		index := f.written - 1
		if i == e.origin.depth {
			index += e.origin.offset
		}
		pointer = pointer.AppendToken(strconv.FormatUint(uint64(index), 10))
	}
	return pointer
}

func (e *Encoder) markLongText[T string | []byte](s slot, text T) {
	if s.uncut || len(text) <= MaxCellChars {
		return
	}
	first := s.start + 1
	last := len(e.buf) - 1
	total := countChars(e.buf[first:last])
	if total <= MaxCellChars {
		return
	}
	e.cuts = append(e.cuts, cut{
		unit:    chars,
		from:    first + skipChars(e.buf[first:last], cellPrefixChars),
		to:      last,
		total:   total,
		offset:  cellPrefixChars,
		pointer: e.pointer(),
	})
}

func countChars(encoded []byte) uint {
	total := uint(0)
	for len(encoded) > 0 {
		encoded = encoded[charWidth(encoded):]
		total++
	}
	return total
}

func skipChars(encoded []byte, n uint) int {
	at := 0
	for ; n > 0 && at < len(encoded); n-- {
		at += charWidth(encoded[at:])
	}
	return at
}

func charWidth(encoded []byte) int {
	switch {
	case encoded[0] == '\\' && encoded[1] == 'u':
		return len(`\u0000`)
	case encoded[0] == '\\':
		return len(`\n`)
	case encoded[0] < utf8.RuneSelf:
		return 1
	}
	_, width := utf8.DecodeRune(encoded)
	return width
}

func (e *Encoder) splice(id string) (jsontext.Value, error) {
	out := e.capped[:0]
	copied := 0
	for _, c := range e.cuts {
		out = append(out, e.buf[copied:c.from]...)
		marker, err := c.marker(id)
		if err != nil {
			return nil, err
		}
		e.scratch = e.quote(e.scratch[:0], marker)
		if c.unit == items {
			out = append(out, ',')
			out = append(out, e.scratch...)
		} else {
			out = append(out, e.scratch[1:len(e.scratch)-1]...)
		}
		copied = c.to
	}
	e.capped = append(out, e.buf[copied:]...)
	return e.capped, e.err
}

func (c cut) marker(id string) (string, error) {
	if id == "" {
		return fmt.Sprintf("[truncated %d %s]", c.total, c.unit), nil
	}
	args, err := json.Marshal(ReadMoreArgs{ID: id, Pointer: c.pointer, Offset: c.offset})
	if err != nil {
		return "", fmt.Errorf("encode %s arguments for pointer %q: %w", ReadMoreTool, c.pointer, err)
	}
	return fmt.Sprintf("[truncated %d %s; %s %s]", c.total, c.unit, ReadMoreTool, args), nil
}
