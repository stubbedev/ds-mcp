package mssql

import (
	stdsql "database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"

	"github.com/stubbedev/ds-mcp/internal/result"
	"github.com/stubbedev/ds-mcp/internal/source/sql"
)

const (
	hexPrefix = "0x"

	formatDate     = time.DateOnly
	formatTime     = "15:04:05.999999999"
	formatDateTime = formatDate + " " + formatTime

	ticksPerSecond = 300
)

// writers are the types that need more than their Go type tells; the names come from types.go of the driver.
var writers = map[string]sql.CellWriter{
	"MONEY":            bytesWriter(writeMoney),
	"SMALLMONEY":       bytesWriter(writeMoney),
	"UNIQUEIDENTIFIER": bytesWriter(writeUUID),
	sql.TypeDate:       timeWriter(func(t time.Time) string { return t.Format(formatDate) }),
	sql.TypeTime:       timeWriter(func(t time.Time) string { return t.Format(formatTime) }),
	sql.TypeDateTime:   timeWriter(func(t time.Time) string { return exactTicks(t).Format(formatDateTime) }),
	"DATETIMEOFFSET":   timeWriter(utc),

	"HIERARCHYID":    bytesWriter(writeHex),
	sql.TypeGeometry: bytesWriter(writeHex),
	"GEOGRAPHY":      bytesWriter(writeHex),
}

func chooseWriter(column *stdsql.ColumnType) sql.CellWriter {
	name := column.DatabaseTypeName()
	if write, ok := writers[name]; ok {
		return write
	}
	return writeValue
}

func writeValue(out *result.Encoder, value any) error {
	if t, ok := value.(time.Time); ok {
		return writeTime(out, t)
	}
	return sql.WriteValue(out, value)
}

// writeTime serves datetime2 and what a sql_variant holds, whose type the driver does not tell.
func writeTime(out *result.Encoder, t time.Time) error {
	text := t.Format(formatDateTime)
	if t.Location() != time.UTC {
		text = utc(t)
	}
	out.String(sql.TrimFraction(text))
	return nil
}

func utc(t time.Time) string { return sql.UTCTimestamp(t.UTC().Format(formatDateTime)) }

func bytesWriter(write func(*result.Encoder, []byte) error) sql.CellWriter {
	return func(out *result.Encoder, value any) error {
		raw, ok := value.([]byte)
		if !ok {
			return sql.WriteValue(out, value)
		}
		return write(out, raw)
	}
}

func timeWriter(format func(time.Time) string) sql.CellWriter {
	return func(out *result.Encoder, value any) error {
		t, ok := value.(time.Time)
		if !ok {
			return sql.WriteValue(out, value)
		}
		out.String(sql.TrimFraction(format(t)))
		return nil
	}
}

func writeMoney(out *result.Encoder, raw []byte) error {
	text := string(raw)
	if sql.FitsNumber(text) {
		out.Number(text)
	} else {
		out.String(text)
	}
	return nil
}

func writeUUID(out *result.Encoder, raw []byte) error {
	var id mssqldb.UniqueIdentifier
	if err := id.Scan(raw); err != nil {
		return fmt.Errorf("read a unique identifier: %w", err)
	}
	out.String(strings.ToLower(id.String()))
	return nil
}

func writeHex(out *result.Encoder, raw []byte) error {
	out.String(hexPrefix + hex.EncodeToString(raw))
	return nil
}

// exactTicks undoes the driver's rounding to milliseconds: a datetime counts
// three-hundredths of a second.
func exactTicks(t time.Time) time.Time {
	ticks := time.Duration(math.Round(float64(t.Nanosecond()) * ticksPerSecond / float64(time.Second)))
	return t.Truncate(time.Second).Add(ticks * time.Second / ticksPerSecond)
}
