package mysql

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"math"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/result"
	sources "github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	typeJSON = "JSON"

	unsignedPrefix = "UNSIGNED "
	bitsPerByte    = 8
	floatBytes     = 4
)

// writers are the types whose bytes are more than text; see fields.go of the driver.
var writers = map[string]func(out *result.Encoder, raw []byte) error{
	"TINYINT":             writeNumber,
	"SMALLINT":            writeNumber,
	"MEDIUMINT":           writeNumber,
	"INT":                 writeNumber,
	"BIGINT":              writeNumber,
	"YEAR":                writeNumber,
	"FLOAT":               writeNumber,
	"DOUBLE":              writeNumber,
	"BIT":                 writeBits,
	sources.TypeTime:      writeTime,
	sources.TypeDateTime:  writeTimestamp,
	sources.TypeTimestamp: writeTimestamp,
	typeJSON:              writeJSON,
	sources.TypeGeometry:  writeGeometry,
	"VECTOR":              writeVector,
}

func chooseWriter(column *sql.ColumnType) sources.CellWriter {
	write, ok := writers[strings.TrimPrefix(column.DatabaseTypeName(), unsignedPrefix)]
	if !ok {
		return sources.WriteValue
	}
	return func(out *result.Encoder, value any) error {
		raw, ok := value.([]byte)
		if !ok {
			return sources.WriteValue(out, value)
		}
		return write(out, raw)
	}
}

func writeNumber(out *result.Encoder, raw []byte) error {
	out.Number(string(raw))
	return nil
}

func writeBits(out *result.Encoder, raw []byte) error {
	var bits uint64
	for _, b := range raw {
		bits = bits<<bitsPerByte | uint64(b)
	}
	out.Uint(bits)
	return nil
}

func writeTime(out *result.Encoder, raw []byte) error {
	out.String(sources.TrimFraction(string(raw)))
	return nil
}

func writeTimestamp(out *result.Encoder, raw []byte) error {
	out.String(sources.UTCTimestamp(string(raw)))
	return nil
}

func writeJSON(out *result.Encoder, raw []byte) error {
	sources.WriteJSON(out, raw)
	return nil
}

func writeVector(out *result.Encoder, raw []byte) error {
	if len(raw)%floatBytes != 0 {
		return errors.New("the server sent a malformed vector")
	}
	out.BeginArray()
	for ; len(raw) > 0; raw = raw[floatBytes:] {
		sources.WriteFloat(out, float64(math.Float32frombits(binary.LittleEndian.Uint32(raw))))
	}
	out.EndArray()
	return nil
}
