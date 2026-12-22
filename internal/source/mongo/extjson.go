package mongo

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/x/bsonx/bsoncore"

	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	lastPlainYear = 9999
	lengthBytes   = 4

	oidKey           = "$oid"
	codeKey          = "$code"
	dateKey          = "$date"
	numberLongKey    = "$numberLong"
	doubleKey        = "$numberDouble"
	decimalKey       = "$numberDecimal"
	symbolKey        = "$symbol"
	binaryKey        = "$binary"
	base64Key        = "base64"
	subTypeKey       = "subType"
	regexKey         = "$regularExpression"
	patternKey       = "pattern"
	optionsKey       = "options"
	undefinedKey     = "$undefined"
	minKey           = "$minKey"
	maxKey           = "$maxKey"
	scopeKey         = "$scope"
	timestampKey     = "$timestamp"
	secondsKey       = "t"
	incrementKey     = "i"
	dbPointerKey     = "$dbPointer"
	refKey           = "$ref"
	idKey            = "$id"
	negativeNaN      = "-NaN"
	notANumber       = "NaN"
	infinity         = "Infinity"
	negativeInfinity = "-Infinity"
)

func writeDocument(out *result.Encoder, document bson.Raw) error {
	out.BeginObject()
	for element, err := range elementsOf(document) {
		if err != nil {
			return err
		}
		out.Key(element.Key())
		if err := writeValue(out, element.Value()); err != nil {
			return err
		}
	}
	out.EndObject()
	return nil
}

// elementsOf walks a document in place, where bson.Raw.Elements builds two slices of its elements.
func elementsOf(document bson.Raw) iter.Seq2[bson.RawElement, error] {
	return func(yield func(bson.RawElement, error) bool) {
		if len(document) == 0 {
			return
		}
		length, rest, ok := bsoncore.ReadLength(document)
		for remaining := int(length) - lengthBytes; ok && remaining > 1; {
			var element bsoncore.Element
			if element, rest, ok = bsoncore.ReadElement(rest); !ok {
				break
			}
			if err := element.Validate(); err != nil {
				yield(nil, fmt.Errorf("read a BSON document: %w", err))
				return
			}
			if !yield(bson.RawElement(element), nil) {
				return
			}
			remaining -= len(element)
		}
		if !ok {
			yield(nil, errors.New("read a BSON document: it is cut short"))
		}
	}
}

func writeArray(out *result.Encoder, array bson.RawArray) error {
	values, err := array.Values()
	if err != nil {
		return fmt.Errorf("read a BSON array: %w", err)
	}
	out.BeginArray()
	for _, value := range values {
		if err := writeValue(out, value); err != nil {
			return err
		}
	}
	out.EndArray()
	return nil
}

// writeValue writes relaxed Extended JSON.
func writeValue(out *result.Encoder, value bson.RawValue) error {
	switch value.Type {
	case bson.TypeEmbeddedDocument:
		return writeDocument(out, value.Document())
	case bson.TypeArray:
		return writeArray(out, value.Array())
	case bson.TypeCodeWithScope:
		return writeCodeWithScope(out, value)
	case bson.TypeNull:
		out.Null()
	case bson.TypeBoolean:
		out.Bool(value.Boolean())
	case bson.TypeInt32:
		out.Int(int64(value.Int32()))
	case bson.TypeInt64:
		out.Int(value.Int64())
	case bson.TypeDouble:
		writeDouble(out, value.Double())
	case bson.TypeString:
		out.String(value.StringValue())
	case bson.TypeObjectID:
		writeTagged(out, oidKey, value.ObjectID().Hex())
	case bson.TypeDecimal128:
		writeTagged(out, decimalKey, value.Decimal128().String())
	case bson.TypeSymbol:
		writeTagged(out, symbolKey, value.Symbol())
	case bson.TypeJavaScript:
		writeTagged(out, codeKey, value.JavaScript())
	case bson.TypeDateTime:
		writeDateTime(out, value.DateTime())
	case bson.TypeBinary:
		subtype, data := value.Binary()
		writePair(out, binaryKey,
			base64Key, base64.StdEncoding.EncodeToString(data),
			subTypeKey, hex.EncodeToString([]byte{subtype}))
	case bson.TypeRegex:
		pattern, options := value.Regex()
		sorted := []rune(options)
		slices.Sort(sorted)
		writePair(out, regexKey, patternKey, pattern, optionsKey, string(sorted))
	case bson.TypeTimestamp:
		writeTimestamp(out, value)
	case bson.TypeDBPointer:
		writeDBPointer(out, value)
	case bson.TypeUndefined:
		out.BeginObject()
		out.Key(undefinedKey)
		out.Bool(true)
		out.EndObject()
	case bson.TypeMinKey:
		writeBound(out, minKey)
	case bson.TypeMaxKey:
		writeBound(out, maxKey)
	default:
		return fmt.Errorf("read a BSON value: unknown type %s", value.Type)
	}
	return nil
}

func writeDouble(out *result.Encoder, v float64) {
	switch {
	case math.IsNaN(v) && math.Signbit(v):
		writeTagged(out, doubleKey, negativeNaN)
	case math.IsNaN(v):
		writeTagged(out, doubleKey, notANumber)
	case math.IsInf(v, 1):
		writeTagged(out, doubleKey, infinity)
	case math.IsInf(v, -1):
		writeTagged(out, doubleKey, negativeInfinity)
	default:
		out.Float(v)
	}
}

func writeDateTime(out *result.Encoder, milliseconds int64) {
	date := time.UnixMilli(milliseconds).UTC()
	if milliseconds >= 0 && date.Year() <= lastPlainYear {
		writeTagged(out, dateKey, date.Format(time.RFC3339Nano))
		return
	}
	out.BeginObject()
	out.Key(dateKey)
	writeTagged(out, numberLongKey, strconv.FormatInt(milliseconds, 10))
	out.EndObject()
}

func writeCodeWithScope(out *result.Encoder, value bson.RawValue) error {
	code, scope := value.CodeWithScope()
	out.BeginObject()
	out.Key(codeKey)
	out.String(code)
	out.Key(scopeKey)
	if err := writeDocument(out, scope); err != nil {
		return err
	}
	out.EndObject()
	return nil
}

func writeTimestamp(out *result.Encoder, value bson.RawValue) {
	seconds, increment := value.Timestamp()
	out.BeginObject()
	out.Key(timestampKey)
	out.BeginObject()
	out.Key(secondsKey)
	out.Uint(uint64(seconds))
	out.Key(incrementKey)
	out.Uint(uint64(increment))
	out.EndObject()
	out.EndObject()
}

func writeDBPointer(out *result.Encoder, value bson.RawValue) {
	namespace, id := value.DBPointer()
	out.BeginObject()
	out.Key(dbPointerKey)
	out.BeginObject()
	out.Key(refKey)
	out.String(namespace)
	out.Key(idKey)
	writeTagged(out, oidKey, id.Hex())
	out.EndObject()
	out.EndObject()
}

func writeTagged(out *result.Encoder, tag, text string) {
	out.BeginObject()
	out.Key(tag)
	out.String(text)
	out.EndObject()
}

func writePair(out *result.Encoder, tag string, fields ...string) {
	out.BeginObject()
	out.Key(tag)
	out.BeginObject()
	for pair := range slices.Chunk(fields, 2) {
		out.Key(pair[0])
		out.String(pair[1])
	}
	out.EndObject()
	out.EndObject()
}

func writeBound(out *result.Encoder, tag string) {
	out.BeginObject()
	out.Key(tag)
	out.Int(1)
	out.EndObject()
}
