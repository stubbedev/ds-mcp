package redis

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
)

const (
	mebibyte      = 1 << 20
	maxReplyBytes = 64 * mebibyte
	minReadBytes  = 512

	verbatimPrefixBytes = len("txt:")
	trueText            = "t"
)

var (
	errReplyTooLarge  = fmt.Errorf("reply is larger than %d MiB; read it in parts, e.g. with SCAN, HSCAN, LRANGE or GETRANGE", maxReplyBytes/mebibyte)
	errReplyTruncated = errors.New("redis reply ends early")

	lineEnd = []byte("\r\n")
)

type replyBuffer struct{ data []byte }

func (b *replyBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > maxReplyBytes {
		return 0, errReplyTooLarge
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

// ReadFrom spares go-redis a temporary copy buffer for every bulk string.
func (b *replyBuffer) ReadFrom(r io.Reader) (int64, error) {
	start := len(b.data)
	for {
		b.data = slices.Grow(b.data, minReadBytes)
		n, err := r.Read(b.data[len(b.data):cap(b.data)])
		b.data = b.data[:len(b.data)+n]
		read := int64(len(b.data) - start)
		switch {
		case errors.Is(err, io.EOF):
			return read, nil
		case err != nil:
			return read, err
		case len(b.data) > maxReplyBytes:
			return read, errReplyTooLarge
		}
	}
}

type kind byte

const (
	kindStatus    kind = '+'
	kindError     kind = '-'
	kindInteger   kind = ':'
	kindBulk      kind = '$'
	kindArray     kind = '*'
	kindNull      kind = '_'
	kindDouble    kind = ','
	kindBoolean   kind = '#'
	kindBulkError kind = '!'
	kindVerbatim  kind = '='
	kindBigNumber kind = '('
	kindMap       kind = '%'
	kindSet       kind = '~'
	kindAttribute kind = '|'
)

type frame struct {
	kind  kind
	text  []byte
	count int
}

func (f frame) isError() bool { return f.kind == kindError || f.kind == kindBulkError }

func (f frame) isText() bool {
	return f.kind == kindBulk || f.kind == kindStatus || f.kind == kindVerbatim
}

func (f frame) isTrue() bool { return string(f.text) == trueText }

func (f frame) isList() bool { return f.kind == kindArray || f.kind == kindSet }

type cursor struct{ rest []byte }

func (c *cursor) next() (frame, error) {
	for {
		f, err := c.read()
		if err != nil || f.kind != kindAttribute {
			return f, err
		}
		if err := c.skip(2 * f.count); err != nil {
			return frame{}, err
		}
	}
}

func (c cursor) peek() (frame, error) { return c.next() }

func (c *cursor) skip(values int) error {
	for ; values > 0; values-- {
		f, err := c.next()
		if err != nil {
			return err
		}
		switch f.kind {
		case kindMap:
			values += 2 * f.count
		default:
			values += f.count
		}
	}
	return nil
}

func (c *cursor) read() (frame, error) {
	line, rest, found := bytes.Cut(c.rest, lineEnd)
	if !found || len(line) == 0 {
		return frame{}, errReplyTruncated
	}
	c.rest = rest
	f := frame{kind: kind(line[0]), text: line[1:]}
	switch f.kind {
	case kindStatus, kindError, kindInteger, kindNull, kindDouble, kindBoolean, kindBigNumber:
		return f, nil
	case kindBulk, kindBulkError, kindVerbatim, kindArray, kindSet, kindMap, kindAttribute:
		return c.readSized(f)
	default:
		return frame{}, fmt.Errorf("redis reply has an unknown type %q", line[0])
	}
}

func (c *cursor) readSized(f frame) (frame, error) {
	size, err := strconv.Atoi(string(f.text))
	if err != nil {
		return frame{}, fmt.Errorf("parse the length of a redis reply: %w", err)
	}
	if size < 0 {
		return frame{kind: kindNull}, nil
	}
	switch f.kind {
	case kindBulk, kindBulkError, kindVerbatim:
		if len(c.rest) < size+len(lineEnd) {
			return frame{}, errReplyTruncated
		}
		f.text = c.rest[:size]
		c.rest = c.rest[size+len(lineEnd):]
		if f.kind == kindVerbatim {
			f.text = f.text[min(verbatimPrefixBytes, size):]
		}
		return f, nil
	default:
		return frame{kind: f.kind, count: size}, nil
	}
}
