package result

import (
	"encoding/json/jsontext"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

type fakeRedactor struct {
	action Action
	names  []string
}

func (f fakeRedactor) Column(tables []string, name string) Action {
	if slices.Contains(f.names, name) {
		return f.action
	}
	for _, table := range tables {
		if slices.Contains(f.names, table+"."+name) {
			return f.action
		}
	}
	return Keep
}

func (fakeRedactor) Text(s string) (string, bool) {
	masked := strings.ReplaceAll(s, "SECRET", "[redacted]")
	return masked, masked != s
}

func (fakeRedactor) Mask(value []byte) string { return "<" + string(value) + ">" }

func masking(names ...string) Redactor  { return fakeRedactor{action: Mask, names: names} }
func dropping(names ...string) Redactor { return fakeRedactor{action: Drop, names: names} }

func encode(t *testing.T, r Redactor, store *Store, write func(*Encoder)) string {
	t.Helper()
	e := New(r)
	defer e.Release()
	write(e)
	out, err := e.Finish(store)
	if err != nil {
		t.Fatal(err)
	}
	if !out.IsValid() {
		t.Fatalf("invalid JSON: %s", out)
	}
	return string(out)
}

func writeJSON(t *testing.T, raw string) func(*Encoder) {
	return func(e *Encoder) {
		if err := e.JSON(jsontext.Value(raw)); err != nil {
			t.Error(err)
		}
	}
}

func TestValues(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		write func(*Encoder)
		want  string
	}{
		{"null", (*Encoder).Null, `null`},
		{"bool", func(e *Encoder) { e.Bool(true) }, `true`},
		{"int", func(e *Encoder) { e.Int(math.MinInt64) }, `-9223372036854775808`},
		{"uint", func(e *Encoder) { e.Uint(math.MaxUint64) }, `18446744073709551615`},
		{"number", func(e *Encoder) { e.Number("9007199254740993") }, `9007199254740993`},
		{"text bytes", func(e *Encoder) { e.Bytes([]byte("é")) }, `"é"`},
		{"binary bytes", func(e *Encoder) { e.Bytes([]byte{0xff, 0x00, 0xAB}) }, `"0xff00ab"`},
		{"binary string", func(e *Encoder) { e.String("\xff") }, `"0xff"`},
		{"escapes", func(e *Encoder) {
			e.String("\x00\x01\b\t\n\v\f\r\x1f \"\\/\x7f\u0080\u2028\u2029<>&é😀\uffff")
		}, `"\u0000\u0001\b\t\n\u000b\f\r\u001f \"\\/` + "\x7f\u0080\u2028\u2029<>&é😀\uffff" + `"`},
		{"containers", func(e *Encoder) {
			e.BeginObject()
			e.Key("b")
			e.BeginArray()
			e.Int(1)
			e.Null()
			e.EndArray()
			e.Key("a\n")
			e.BeginObject()
			e.EndObject()
			e.EndObject()
		}, `{"b":[1,null],"a\n":{}}`},
		{"table", func(e *Encoder) {
			e.BeginTable([]string{"a", "a"})
			e.BeginRow()
			e.Int(1)
			e.String("x")
			e.EndRow()
			e.EndTable(true)
		}, `{"columns":["a","a"],"rows":[[1,"x"]],"row_count":1,"truncated":true}`},
		{"empty table keeps its columns", func(e *Encoder) {
			e.BeginTable([]string{"id"})
			e.EndTable(false)
		}, `{"columns":["id"],"rows":[],"row_count":0,"truncated":false}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := encode(t, nil, nil, tt.write); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Vectors printed by serde_json 1.0.157, the version v0.4.2 locks.
func TestFloatsMatchSerdeJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		value float64
		want  string
	}{
		{0, "0.0"},
		{math.Copysign(0, -1), "-0.0"},
		{1, "1.0"},
		{-1.5, "-1.5"},
		{0.1, "0.1"},
		{100, "100.0"},
		{1e15, "1000000000000000.0"},
		{9007199254740992, "9007199254740992.0"},
		{1234567890123456.8, "1234567890123456.8"},
		{1e16, "1e+16"},
		{1.5e16, "1.5e+16"},
		{12345678901234568, "1.2345678901234568e+16"},
		{1e21, "1e+21"},
		{1e23, "1e+23"},
		{1e100, "1e+100"},
		{math.MaxFloat64, "1.7976931348623157e+308"},
		{math.MaxFloat32, "3.4028234663852886e+38"},
		{1e-4, "0.0001"},
		{1e-5, "0.00001"},
		{1.234e-5, "0.00001234"},
		{1e-6, "1e-6"},
		{1.234e-6, "1.234e-6"},
		{1e-7, "1e-7"},
		{1e-100, "1e-100"},
		{2.2250738585072014e-308, "2.2250738585072014e-308"},
		{5e-324, "5e-324"},
	} {
		if got := encode(t, nil, nil, func(e *Encoder) { e.Float(tt.value) }); got != tt.want {
			t.Errorf("Float(%g) = %s, want %s", tt.value, got, tt.want)
		}
	}
}

// Vectors printed by serde_json 1.0.157 except two: it rejects 1e400, and its
// default parser is one unit off for 123456789.123456789123456789.
func TestNumberLiteralsMatchSerdeJSON(t *testing.T) {
	t.Parallel()
	for literal, want := range map[string]string{
		"0":                            "0",
		"-0":                           "-0.0",
		"-1":                           "-1",
		"1.0":                          "1.0",
		"1.10":                         "1.1",
		"1E5":                          "100000.0",
		"1e+5":                         "100000.0",
		"0e10":                         "0.0",
		"-0.0":                         "-0.0",
		"1e16":                         "1e+16",
		"1e-400":                       "0.0",
		"9007199254740993":             "9007199254740993",
		"18446744073709551615":         "18446744073709551615",
		"18446744073709551616":         "1.8446744073709552e+19",
		"-9223372036854775808":         "-9223372036854775808",
		"-9223372036854775809":         "-9.223372036854776e+18",
		"123456789.123456789123456789": "123456789.12345679",
		"0.30000000000000004":          "0.30000000000000004",
		"1e400":                        "1e400",
	} {
		if got := encode(t, nil, nil, writeJSON(t, literal)); got != want {
			t.Errorf("JSON(%s) = %s, want %s", literal, got, want)
		}
		if got := encode(t, nil, nil, func(e *Encoder) { e.Number(literal) }); got != want {
			t.Errorf("Number(%s) = %s, want %s", literal, got, want)
		}
	}
}

func TestMisuseSurfacesFromFinish(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(*Encoder){
		"nothing written":     func(*Encoder) {},
		"two roots":           func(e *Encoder) { e.Null(); e.Null() },
		"unclosed":            func(e *Encoder) { e.BeginArray() },
		"wrong end":           func(e *Encoder) { e.BeginArray(); e.EndObject() },
		"end without begin":   func(e *Encoder) { e.EndArray() },
		"key at root":         func(e *Encoder) { e.Key("a") },
		"key in array":        func(e *Encoder) { e.BeginArray(); e.Key("a"); e.Null(); e.EndArray() },
		"key without value":   func(e *Encoder) { e.BeginObject(); e.Key("a"); e.EndObject() },
		"two keys":            func(e *Encoder) { e.BeginObject(); e.Key("a"); e.Key("b"); e.Null(); e.EndObject() },
		"value without key":   func(e *Encoder) { e.BeginObject(); e.Null(); e.EndObject() },
		"field without value": func(e *Encoder) { e.Null(); e.Field("a") },
		"NaN":                 func(e *Encoder) { e.Float(math.NaN()) },
		"infinity":            func(e *Encoder) { e.Float(math.Inf(-1)) },
		"not a number":        func(e *Encoder) { e.Number("NaN") },
		"padded number":       func(e *Encoder) { e.Number("1 ") },
		"empty number":        func(e *Encoder) { e.Number("") },
		"row outside table":   func(e *Encoder) { e.BeginArray(); e.BeginRow(); e.EndRow(); e.EndArray() },
		"row end at root":     func(e *Encoder) { e.EndRow() },
		"table end at root":   func(e *Encoder) { e.EndTable(false) },
		"open row at table end": func(e *Encoder) {
			e.BeginTable(nil)
			e.BeginRow()
			e.EndTable(false)
		},
		"short row": func(e *Encoder) {
			e.BeginTable([]string{"a", "b"})
			e.BeginRow()
			e.Int(1)
			e.EndRow()
			e.EndTable(false)
		},
		"table as object member without key": func(e *Encoder) { e.BeginObject(); e.BeginTable([]string{"a"}); e.EndTable(false) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, r := range []Redactor{nil, masking("a")} {
				e := New(r)
				write(e)
				if out, err := e.Finish(NewStore()); err == nil {
					t.Errorf("Finish = %s, want an error", out)
				}
				e.Release()
			}
		})
	}
}

func TestRedaction(t *testing.T) {
	t.Parallel()
	table := func(columns []string, cells ...func(*Encoder)) func(*Encoder) {
		return func(e *Encoder) {
			e.BeginTable(columns)
			e.BeginRow()
			for _, cell := range cells {
				cell(e)
			}
			e.EndRow()
			e.EndTable(false)
		}
	}
	text := func(s string) func(*Encoder) { return func(e *Encoder) { e.String(s) } }
	number := func(v float64) func(*Encoder) { return func(e *Encoder) { e.Float(v) } }
	for _, tt := range []struct {
		name     string
		redactor Redactor
		write    func(*Encoder)
		want     string
	}{
		{
			"matched cells are masked and null stays null", masking("email", "gone"),
			table([]string{"id", "email", "gone"}, number(1), text("a\n"), (*Encoder).Null),
			`{"columns":["id","email","gone"],"rows":[[1.0,"<a\n>",null]],"row_count":1,"truncated":false}`,
		},
		{
			"drop removes column and cells", dropping("email"),
			table([]string{"email", "id", "email"}, text("a"), number(1), (*Encoder).Null),
			`{"columns":["id"],"rows":[[1.0]],"row_count":1,"truncated":false}`,
		},
		{
			"a masked cell is masked whole and hashed as compact JSON", masking("meta", "email"),
			table([]string{"meta"}, writeJSON(t, `{ "email": "SECRET", "n": [1.10, true] }`)),
			`{"columns":["meta"],"rows":[["<{\"email\":\"SECRET\",\"n\":[1.1,true]}>"]],"row_count":1,"truncated":false}`,
		},
		{
			"nested JSON cells redact by key", masking("email"),
			table([]string{"meta"}, writeJSON(t, `{"email":"a","x":{"email":7}}`)),
			`{"columns":["meta"],"rows":[[{"email":"<a>","x":{"email":"<7>"}}]],"row_count":1,"truncated":false}`,
		},
		{
			"text detection reaches unmatched cells", masking(),
			table([]string{"note"}, text("a SECRET b")),
			`{"columns":["note"],"rows":[["a [redacted] b"]],"row_count":1,"truncated":false}`,
		},
		{
			"column names are not data", masking("columns", "rows", "row_count", "SECRET"),
			table([]string{"SECRET"}, (*Encoder).Null),
			`{"columns":["SECRET"],"rows":[[null]],"row_count":1,"truncated":false}`,
		},
		{"bare text", masking(), text("SECRET"), `"[redacted]"`},
		{"bare bytes", masking(), func(e *Encoder) { e.Bytes([]byte("SECRET")) }, `"[redacted]"`},
		{"field names a bare value", masking("password"), func(e *Encoder) {
			e.BeginObject()
			e.Key("result")
			e.Field("password")
			e.String("hunter2")
			e.EndObject()
		}, `{"result":"<hunter2>"}`},
		{"a dropped field takes its member along", dropping("password"), func(e *Encoder) {
			e.BeginObject()
			e.Key("result")
			e.Field("password")
			e.String("hunter2")
			e.Key("ok")
			e.Bool(true)
			e.EndObject()
		}, `{"ok":true}`},
		{"a dropped root is null", dropping("password"), func(e *Encoder) {
			e.Field("password")
			e.BeginArray()
			e.String("hunter2")
			e.EndArray()
		}, `null`},
		{"field covers one array element", masking("password"), func(e *Encoder) {
			e.BeginArray()
			e.Field("password")
			e.String("hunter2")
			e.Field("id")
			e.String("1")
			e.EndArray()
		}, `["<hunter2>","1"]`},
		{
			"objects at any depth", masking("email"),
			writeJSON(t, `{"d":[{"_id":1,"user":{"email":"a","age":3,"x":["SECRET"]}}]}`),
			`{"d":[{"_id":1,"user":{"email":"<a>","age":3,"x":["[redacted]"]}}]}`,
		},
		{
			"drop removes members with their containers", dropping("email"),
			writeJSON(t, `{"email":{"a":[1]},"b":{"email":2},"c":[{"email":[]}]}`),
			`{"b":{},"c":[{}]}`,
		},
		{
			"JSON tables are positional", masking("email"),
			writeJSON(t, `{"columns":["id","email"],"rows":[[1,"a"],[2,null]],"row_count":2}`),
			`{"columns":["id","email"],"rows":[[1,"<a>"],[2,null]],"row_count":2}`,
		},
		{
			"rows before columns", dropping("email"),
			writeJSON(t, `{"rows":[["a",1]], "columns" : ["email","id"]}`),
			`{"rows":[[1]],"columns":["id"]}`,
		},
		{
			"column objects", masking("password"),
			writeJSON(t, `{"columns":[{"type":"text","name":"password"},{"name":"n"},{"name":1}],"rows":[["a","b","c"]]}`),
			`{"columns":[{"type":"text","name":"password"},{"name":"n"},{"name":1}],"rows":[["<a>","b","c"]]}`,
		},
		{
			"dropped column objects", dropping("password"),
			writeJSON(t, `{"columns":[{"name":"password"},{"name":"n"}],"rows":[["a","b"]]}`),
			`{"columns":[{"name":"n"}],"rows":[["b"]]}`,
		},
		{
			"escaped member names", masking("password"),
			writeJSON(t, `{"\u0063olumns":["\u0070assword"],"ro\u0077s":[["a"]]}`),
			`{"columns":["password"],"rows":[["<a>"]]}`,
		},
		{
			"tables nested in cells and beside members", masking("email"),
			writeJSON(t, `{"email":"a","columns":["t","email"],"rows":[[{"columns":["x","email"],"rows":[[1,2,3]]},4]]}`),
			`{"email":"<a>","columns":["t","email"],"rows":[[{"columns":["x","email"],"rows":[[1,"<2>",3]]},"<4>"]]}`,
		},
		{
			"rows that are not arrays redact by key", masking("email"),
			writeJSON(t, `{"columns":["a"],"rows":[{"email":"x"},"SECRET"]}`),
			`{"columns":["a"],"rows":[{"email":"<x>"},"[redacted]"]}`,
		},
		{
			"columns without rows are ordinary members", masking("email"),
			writeJSON(t, `{"columns":[{"email":"x"}],"rows":1}`),
			`{"columns":[{"email":"<x>"}],"rows":1}`,
		},
		{
			"the last of repeated columns decides", masking("email"),
			writeJSON(t, `{"columns":["id"],"rows":[["a"]],"columns":["email"]}`),
			`{"columns":["email"],"rows":[["<a>"]]}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := encode(t, tt.redactor, nil, tt.write); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestQualifiedPatternsNeedTheTable(t *testing.T) {
	t.Parallel()
	e := New(masking("users.address"))
	defer e.Release()
	for _, tt := range []struct {
		tables []string
		want   bool
	}{{nil, false}, {[]string{"users"}, true}, {[]string{"warehouses"}, false}} {
		e.SetTables(tt.tables...)
		if got := e.Sensitive("address"); got != tt.want {
			t.Errorf("Sensitive with tables %v = %t, want %t", tt.tables, got, tt.want)
		}
	}
	if !e.Redacts() {
		t.Error("Redacts = false with a redactor")
	}
}

func TestJSONRepeatedNamesKeepTheLastValue(t *testing.T) {
	t.Parallel()
	got := encode(t, nil, nil, writeJSON(t, `[{"a":1,"b":{"c":[],"\u0063":2},"a":3}, {}]`))
	if want := `[{"a":3,"b":{"c":2}},{}]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestJSONSyntaxErrorsWriteNothing(t *testing.T) {
	t.Parallel()
	for _, r := range []Redactor{nil, masking("k")} {
		for _, raw := range []string{"", " ", "[1,]", `{"a":1`, "1 2", `"\ud800"`, "\"\x01\"", "nul", `{"a":1,"a":2,}`} {
			got := encode(t, r, nil, func(e *Encoder) {
				e.BeginObject()
				e.Key("k")
				err := e.JSON(jsontext.Value(raw))
				if err == nil || errors.Is(err, io.EOF) {
					t.Errorf("JSON(%q) = %v, want a syntax error", raw, err)
				}
				e.Null()
				e.EndObject()
			})
			if got != `{"k":null}` {
				t.Errorf("after JSON(%q): %s", raw, got)
			}
		}
	}
}

func TestReleasedEncoderCarriesNothingOver(t *testing.T) {
	t.Parallel()
	e := New(masking("a"))
	e.SetTables("t")
	e.BeginTable([]string{"a"})
	e.Field("a")
	e.Release()
	if got := encode(t, nil, nil, func(e *Encoder) { e.String("x") }); got != `"x"` {
		t.Errorf("got %s", got)
	}
}
