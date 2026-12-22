package postgres

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

// typeWriter writes a value that is not NULL from its text format, which it may overwrite.
type typeWriter func(out *result.Encoder, text []byte) error

const (
	float4Bits = 32
	float8Bits = 64

	truth     = 't'
	hexPrefix = `\x`

	utcSuffix          = "+00"
	eraSuffix          = " BC"
	zonedLayout        = "2006-01-02 15:04:05.999999999Z07:00"
	timestampLayout    = "2006-01-02 15:04:05.999999999"
	defaultDelimiter   = ','
	boxDelimiter       = ';'
	describeType       = `SELECT typlen = -1 AND typcategory = 'A', typelem, typbasetype, typdelim FROM pg_catalog.pg_type WHERE oid = $1`
	describeTypeFields = 4
)

var scalarWriters = map[uint32]typeWriter{
	pgtype.BoolOID:        writeBool,
	pgtype.Int2OID:        writeNumber,
	pgtype.Int4OID:        writeNumber,
	pgtype.Int8OID:        writeNumber,
	pgtype.Float4OID:      writeFloat(float4Bits),
	pgtype.Float8OID:      writeFloat(float8Bits),
	pgtype.ByteaOID:       writeBytea,
	pgtype.JSONOID:        writeJSON,
	pgtype.JSONBOID:       writeJSON,
	pgtype.TimeOID:        writeTime,
	pgtype.TimestampOID:   writeTime,
	pgtype.TimestamptzOID: writeTimestamptz,
}

func writeBool(out *result.Encoder, text []byte) error {
	out.Bool(text[0] == truth)
	return nil
}

func writeNumber(out *result.Encoder, text []byte) error {
	out.Number(string(text))
	return nil
}

func writeFloat(bits int) typeWriter {
	return func(out *result.Encoder, text []byte) error {
		v, err := strconv.ParseFloat(string(text), bits)
		if err != nil {
			return fmt.Errorf("read a floating-point number: %w", err)
		}
		sql.WriteFloat(out, v)
		return nil
	}
}

func writeText(out *result.Encoder, text []byte) error {
	out.Bytes(text)
	return nil
}

func writeJSON(out *result.Encoder, text []byte) error {
	sql.WriteJSON(out, text)
	return nil
}

// writeBytea keeps the text of a server that is set to bytea_output = escape.
func writeBytea(out *result.Encoder, text []byte) error {
	digits, ok := bytes.CutPrefix(text, []byte(hexPrefix))
	if !ok {
		return writeText(out, text)
	}
	n, err := hex.Decode(digits, digits)
	if err != nil {
		return fmt.Errorf("read a bytea: %w", err)
	}
	out.Bytes(digits[:n])
	return nil
}

func writeTime(out *result.Encoder, text []byte) error {
	out.String(sql.TrimFraction(string(text)))
	return nil
}

// writeTimestamptz converts to UTC when a SET statement moved the session to
// another zone. Infinity and years RFC 3339 cannot express stay as they are.
func writeTimestamptz(out *result.Encoder, text []byte) error {
	value := string(text)
	switch local, utc := strings.CutSuffix(value, utcSuffix); {
	case utc:
		value = sql.UTCTimestamp(local)
	case !strings.HasSuffix(value, eraSuffix):
		zoned := value
		if len(zoned) > len(utcSuffix) && strings.LastIndexAny(zoned, "+-") == len(zoned)-len(utcSuffix) {
			zoned += ":00"
		}
		if parsed, err := time.Parse(zonedLayout, zoned); err == nil {
			value = sql.UTCTimestamp(parsed.UTC().Format(timestampLayout))
		}
	}
	out.String(value)
	return nil
}

// typeWriters finds out how to write the types a server defines itself.
type typeWriters struct {
	config  *pgx.ConnConfig
	builtin *pgtype.Map
	mu      sync.Mutex
	known   map[uint32]typeWriter
}

func newTypeWriters(config *pgx.ConnConfig) *typeWriters {
	return &typeWriters{config: config, builtin: pgtype.NewMap(), known: map[uint32]typeWriter{}}
}

func (t *typeWriters) of(ctx context.Context, oid uint32) (typeWriter, error) {
	if writer, ok := t.builtinWriter(oid); ok {
		return writer, nil
	}
	if writer, ok := t.cached(oid); ok {
		return writer, nil
	}
	writer, err := t.lookUp(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("look up the type with oid %d: %w", oid, err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.known[oid] = writer
	return writer, nil
}

func (t *typeWriters) cached(oid uint32) (typeWriter, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	writer, ok := t.known[oid]
	return writer, ok
}

func (t *typeWriters) builtinWriter(oid uint32) (typeWriter, bool) {
	if writer, ok := scalarWriters[oid]; ok {
		return writer, true
	}
	known, ok := t.builtin.TypeForOID(oid)
	if !ok {
		return nil, false
	}
	list, ok := known.Codec.(*pgtype.ArrayCodec)
	if !ok {
		return writeText, true
	}
	element, ok := scalarWriters[list.ElementType.OID]
	if !ok {
		element = writeText
	}
	delimiter := byte(defaultDelimiter)
	if list.ElementType.OID == pgtype.BoxOID {
		delimiter = boxDelimiter
	}
	return arrayWriter(element, delimiter), true
}

// lookUp needs a connection of its own: the one of the query is busy, and
// waiting for another one of the pool could wait for a query that waits too.
func (t *typeWriters) lookUp(ctx context.Context, oid uint32) (writer typeWriter, err error) {
	conn, err := pgx.ConnectConfig(ctx, t.config)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, conn.Close(ctx)) }()
	return t.describe(ctx, conn, oid)
}

func (t *typeWriters) describe(ctx context.Context, conn *pgx.Conn, oid uint32) (typeWriter, error) {
	if writer, ok := t.builtinWriter(oid); ok {
		return writer, nil
	}
	read := statement{text: describeType, parameters: []string{formatOID(oid)}}.run(ctx, conn.PgConn()).Read()
	if read.Err != nil {
		return nil, read.Err
	}
	if len(read.Rows) == 0 || len(read.Rows[0]) != describeTypeFields {
		return writeText, nil
	}
	isArray, element, base, delimiter := read.Rows[0][0], read.Rows[0][1], read.Rows[0][2], read.Rows[0][3]
	related := base
	if isArray[0] == truth {
		related = element
	}
	next, err := strconv.ParseUint(string(related), 10, 32)
	if err != nil {
		return nil, err
	}
	if next == 0 {
		return writeText, nil
	}
	writer, err := t.describe(ctx, conn, uint32(next))
	if err != nil || isArray[0] != truth {
		return writer, err
	}
	return arrayWriter(writer, delimiter[0]), nil
}

func formatOID(oid uint32) string { return strconv.FormatUint(uint64(oid), 10) }
