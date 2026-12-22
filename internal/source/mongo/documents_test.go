package mongo

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/result"
)

func marshal(t *testing.T, document bson.D) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rawDocuments(t *testing.T, texts ...string) []bson.Raw {
	t.Helper()
	raws := make([]bson.Raw, len(texts))
	for i, text := range texts {
		var document bson.D
		if err := bson.UnmarshalExtJSON([]byte(text), false, &document); err != nil {
			t.Fatal(err)
		}
		raws[i] = marshal(t, document)
	}
	return raws
}

func written(t *testing.T, redactor result.Redactor, write func(*result.Encoder) error) string {
	t.Helper()
	out := result.New(redactor)
	defer out.Release()
	if err := write(out); err != nil {
		t.Fatal(err)
	}
	value, err := out.Finish(result.NewStore())
	if err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func reading(limit int, raws []bson.Raw) *documents {
	return &documents{limit: limit, fetch: func(context.Context) (bson.Raw, error) {
		if len(raws) == 0 {
			return nil, nil
		}
		next := raws[0]
		raws = raws[1:]
		return next, nil
	}}
}

func TestWriteDocuments(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		limit     int
		documents []string
		want      string
	}{
		"uniform": {
			10,
			[]string{`{"_id":1,"sku":"A1","nested":{"qty":2}}`, `{"_id":2,"sku":"B2","nested":{"qty":5}}`},
			`{"columns":["_id","sku","nested"],"rows":[[1,"A1",{"qty":2}],[2,"B2",{"qty":5}]],"row_count":2,"truncated":false}`,
		},
		"uniform in another order": {
			10,
			[]string{`{"_id":1,"sku":"A1"}`, `{"sku":"B2","_id":2}`},
			`{"columns":["_id","sku"],"rows":[[1,"A1"],[2,"B2"]],"row_count":2,"truncated":false}`,
		},
		"null is a value": {
			10,
			[]string{`{"a":1}`, `{"a":null}`},
			`{"columns":["a"],"rows":[[1],[null]],"row_count":2,"truncated":false}`,
		},
		"exactly the limit": {
			2,
			[]string{`{"a":1}`, `{"a":2}`},
			`{"columns":["a"],"rows":[[1],[2]],"row_count":2,"truncated":false}`,
		},
		"over the limit": {
			2,
			[]string{`{"a":1}`, `{"a":2}`, `{"a":3}`},
			`{"columns":["a"],"rows":[[1],[2]],"row_count":2,"truncated":true}`,
		},
		"other fields beyond the limit": {
			2,
			[]string{`{"a":1}`, `{"a":2}`, `{"b":3}`},
			`{"columns":["a"],"rows":[[1],[2]],"row_count":2,"truncated":true}`,
		},
		"a missing field":   {10, []string{`{"a":1,"b":2}`, `{"a":3}`}, `{"documents":[{"a":1,"b":2},{"a":3}],"count":2,"has_more":false}`},
		"an extra field":    {10, []string{`{"a":1}`, `{"a":2,"b":3}`, `{"a":4}`}, `{"documents":[{"a":1},{"a":2,"b":3},{"a":4}],"count":3,"has_more":false}`},
		"another field":     {10, []string{`{"a":1}`, `{"b":2}`}, `{"documents":[{"a":1},{"b":2}],"count":2,"has_more":false}`},
		"mixed and cut":     {2, []string{`{"a":1}`, `{"b":2}`, `{"c":3}`}, `{"documents":[{"a":1},{"b":2}],"count":2,"has_more":true}`},
		"without fields":    {10, []string{`{}`, `{}`}, `{"documents":[{},{}],"count":2,"has_more":false}`},
		"without documents": {10, nil, `{"documents":[],"count":0,"has_more":false}`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := written(t, nil, func(out *result.Encoder) error {
				return reading(tc.limit, rawDocuments(t, tc.documents...)).write(t.Context(), out)
			})
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestRepeatedFieldNamesAreNotATable(t *testing.T) {
	t.Parallel()
	repeated := marshal(t, bson.D{{Key: "a", Value: 1}, {Key: "a", Value: 2}})
	plain := marshal(t, bson.D{{Key: "a", Value: 1}, {Key: "b", Value: 2}})
	for name, raws := range map[string][]bson.Raw{"first": {repeated, plain}, "second": {plain, repeated}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := written(t, nil, func(out *result.Encoder) error { return reading(9, raws).write(t.Context(), out) })
			if !strings.HasPrefix(got, `{"documents":`) || !strings.Contains(got, `{"a":1,"b":2}`) {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestLookAheadIsBounded(t *testing.T) {
	t.Parallel()
	large := marshal(t, bson.D{{Key: "a", Value: strings.Repeat("x", maxLookAheadBytes/4)}})
	fetched := 0
	read := &documents{limit: 100, fetch: func(context.Context) (bson.Raw, error) {
		fetched++
		return large, nil
	}}
	seen, err := read.lookAhead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if fetched > 5 || seen.columns != nil {
		t.Errorf("held %d documents of %d bytes, table = %v", fetched, len(large), seen.columns != nil)
	}
}

func TestFetchErrorsStopTheResult(t *testing.T) {
	t.Parallel()
	lost := errors.New("connection lost")
	for _, readable := range []int{0, 1, 2, 3} {
		raws := rawDocuments(t, `{"a":1}`, `{"b":1}`, `{"b":1}`)[:readable]
		read := &documents{limit: 3, fetch: func(context.Context) (bson.Raw, error) {
			if len(raws) == 0 {
				return nil, lost
			}
			next := raws[0]
			raws = raws[1:]
			return next, nil
		}}
		out := result.New(nil)
		if err := read.write(t.Context(), out); !errors.Is(err, lost) {
			t.Errorf("after %d documents: error = %v, want %v", readable, err, lost)
		}
		out.Release()
	}
}

func TestPIIByFieldName(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		mode      config.PIIMode
		documents []string
		want      string
	}{
		"table": {
			config.PIIRedact,
			[]string{`{"_id":1,"email":"x"}`},
			`{"columns":["_id","email"],"rows":[[1,"[redacted]"]],"row_count":1,"truncated":false}`,
		},
		"nested in a cell": {
			config.PIIRedact,
			[]string{`{"_id":1,"b":{"email":{"$oid":"507f1f77bcf86cd799439011"}}}`},
			`{"columns":["_id","b"],"rows":[[1,{"email":"[redacted]"}]],"row_count":1,"truncated":false}`,
		},
		"list": {
			config.PIIRedact,
			[]string{`{"a":1}`, `{"email":["x"]}`},
			`{"documents":[{"a":1},{"email":"[redacted]"}],"count":2,"has_more":false}`,
		},
		"dropped column": {
			config.PIIDrop,
			[]string{`{"_id":1,"email":"x"}`},
			`{"columns":["_id"],"rows":[[1]],"row_count":1,"truncated":false}`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			filter := pii.New(config.PIIRules{Columns: []string{"email"}, Mode: tc.mode})
			got := written(t, filter, func(out *result.Encoder) error {
				return reading(10, rawDocuments(t, tc.documents...)).write(t.Context(), out)
			})
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestWriteValue(t *testing.T) {
	t.Parallel()
	id := bson.ObjectID{0x50, 0x7f, 0x1f, 0x77, 0xbc, 0xf8, 0x6c, 0xd7, 0x99, 0x43, 0x90, 0x11}
	decimal := func(text string) bson.Decimal128 {
		d, err := bson.ParseDecimal128(text)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{"null", nil, `null`},
		{"bool", true, `true`},
		{"string", "blåbær \"x\"", `"blåbær \"x\""`},
		{"int32", int32(-7), `-7`},
		{"int64 beyond 2^53", int64(math.MaxInt64), `9223372036854775807`},
		{"smallest int64", int64(math.MinInt64), `-9223372036854775808`},
		{"double", 1.5, `1.5`},
		{"whole double", 3.0, `3.0`},
		{"large double", 1e300, `1e+300`},
		{"negative zero", math.Copysign(0, -1), `-0.0`},
		{"NaN", math.Copysign(math.NaN(), 1), `{"$numberDouble":"NaN"}`},
		{"negative NaN", math.Copysign(math.NaN(), -1), `{"$numberDouble":"-NaN"}`},
		{"infinity", math.Inf(1), `{"$numberDouble":"Infinity"}`},
		{"negative infinity", math.Inf(-1), `{"$numberDouble":"-Infinity"}`},
		{"decimal", decimal("12.50"), `{"$numberDecimal":"12.50"}`},
		{"small decimal", decimal("0.000001"), `{"$numberDecimal":"0.000001"}`},
		{"tiny decimal", decimal("-1.20E-9"), `{"$numberDecimal":"-1.20E-9"}`},
		{"large decimal", decimal("1E+3"), `{"$numberDecimal":"1E+3"}`},
		{"decimal zero", decimal("-0.00"), `{"$numberDecimal":"-0.00"}`},
		{"decimal zero with exponent", decimal("0E+3"), `{"$numberDecimal":"0E+3"}`},
		{"decimal of 34 digits", decimal("1234567890123456789012345678901234"), `{"$numberDecimal":"1234567890123456789012345678901234"}`},
		{"decimal NaN", decimal("NaN"), `{"$numberDecimal":"NaN"}`},
		{"decimal infinity", decimal("-Infinity"), `{"$numberDecimal":"-Infinity"}`},
		{"date", bson.DateTime(1767323045120), `{"$date":"2026-01-02T03:04:05.12Z"}`},
		{"whole date", bson.DateTime(1767323045000), `{"$date":"2026-01-02T03:04:05Z"}`},
		{"epoch", bson.DateTime(0), `{"$date":"1970-01-01T00:00:00Z"}`},
		{"date before 1970", bson.DateTime(-1000), `{"$date":{"$numberLong":"-1000"}}`},
		{"last plain date", bson.DateTime(253402300799999), `{"$date":"9999-12-31T23:59:59.999Z"}`},
		{"date after 9999", bson.DateTime(253402300800000), `{"$date":{"$numberLong":"253402300800000"}}`},
		{"largest date", bson.DateTime(math.MaxInt64), `{"$date":{"$numberLong":"9223372036854775807"}}`},
		{"object id", id, `{"$oid":"507f1f77bcf86cd799439011"}`},
		{"binary", bson.Binary{Data: []byte{0xff, 0}}, `{"$binary":{"base64":"/wA=","subType":"00"}}`},
		{"empty binary", bson.Binary{}, `{"$binary":{"base64":"","subType":"00"}}`},
		{"old binary", bson.Binary{Subtype: 2, Data: []byte{1, 2}}, `{"$binary":{"base64":"AQI=","subType":"02"}}`},
		{"uuid", bson.Binary{Subtype: 4, Data: make([]byte, 16)}, `{"$binary":{"base64":"AAAAAAAAAAAAAAAAAAAAAA==","subType":"04"}}`},
		{"user binary", bson.Binary{Subtype: 0x80, Data: []byte{1}}, `{"$binary":{"base64":"AQ==","subType":"80"}}`},
		{"regex", bson.Regex{Pattern: "^a", Options: "xi"}, `{"$regularExpression":{"pattern":"^a","options":"ix"}}`},
		{"timestamp", bson.Timestamp{T: math.MaxUint32, I: 2}, `{"$timestamp":{"t":4294967295,"i":2}}`},
		{"min key", bson.MinKey{}, `{"$minKey":1}`},
		{"max key", bson.MaxKey{}, `{"$maxKey":1}`},
		{"undefined", bson.Undefined{}, `{"$undefined":true}`},
		{"db pointer", bson.DBPointer{DB: "db.c", Pointer: id}, `{"$dbPointer":{"$ref":"db.c","$id":{"$oid":"507f1f77bcf86cd799439011"}}}`},
		{"symbol", bson.Symbol("s"), `{"$symbol":"s"}`},
		{"code", bson.JavaScript("f()"), `{"$code":"f()"}`},
		{"code with scope", bson.CodeWithScope{Code: "f()", Scope: bson.D{{Key: "x", Value: math.Inf(1)}}}, `{"$code":"f()","$scope":{"x":{"$numberDouble":"Infinity"}}}`},
		{"array", bson.A{int32(1), "x", nil, bson.A{}}, `[1,"x",null,[]]`},
		{"document", bson.D{{Key: "b", Value: int32(1)}, {Key: "a", Value: id}}, `{"b":1,"a":{"$oid":"507f1f77bcf86cd799439011"}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			document := marshal(t, bson.D{{Key: "v", Value: tc.value}})
			got := written(t, nil, func(out *result.Encoder) error { return writeDocument(out, document) })
			if want := `{"v":` + tc.want + `}`; got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

func TestCorruptDocumentsAreReported(t *testing.T) {
	t.Parallel()
	document := marshal(t, bson.D{{Key: "v", Value: "text"}})
	out := result.New(nil)
	defer out.Release()
	if err := writeDocument(out, document[:len(document)-3]); err == nil {
		t.Error("a cut document was written")
	}
}
