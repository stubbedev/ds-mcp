package result

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

type page struct {
	Value   jsontext.Value `json:"value"`
	Offset  uint           `json:"offset"`
	Length  uint           `json:"length"`
	Total   uint           `json:"total"`
	HasMore bool           `json:"has_more"`
}

func decode[T any](t testing.TB, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %.200s: %v", raw, err)
	}
	return v
}

func markerArgs(t testing.TB, text string) ReadMoreArgs {
	t.Helper()
	_, rest, found := strings.Cut(text, "; "+ReadMoreTool+" ")
	args, closed := strings.CutSuffix(rest, "]")
	if !found || !closed {
		t.Fatalf("no marker in %.700q", text)
	}
	var parsed ReadMoreArgs
	if err := json.Unmarshal([]byte(args), &parsed, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("marker arguments %s: %v", args, err)
	}
	return parsed
}

func readPage(t testing.TB, store *Store, args ReadMoreArgs) page {
	t.Helper()
	raw, err := store.Page(args)
	if err != nil {
		t.Fatal(err)
	}
	return decode[page](t, raw)
}

func TestCutStringCarriesReadMoreArguments(t *testing.T) {
	t.Parallel()
	store := NewStore()
	long := strings.Repeat("é\n", 4500)
	out := encode(t, nil, store, func(e *Encoder) {
		e.BeginTable([]string{"c"})
		e.BeginRow()
		e.String(long)
		e.EndRow()
		e.EndTable(false)
	})
	cell := decode[struct{ Rows [][]string }](t, []byte(strings.Replace(out, `"rows"`, `"Rows"`, 1))).Rows[0][0]
	args := markerArgs(t, cell)
	want := strings.Repeat("é\n", 256) +
		`[truncated 9000 chars; read_more {"id":"` + args.ID + `","pointer":"/rows/0/0","offset":512}]`
	if cell != want {
		t.Fatalf("got  %q\nwant %q", cell, want)
	}
	if len(args.ID) != 12 {
		t.Errorf("id %q is not 12 characters", args.ID)
	}
	p := readPage(t, store, args)
	value := decode[string](t, p.Value)
	if p.Offset != 512 || p.Length != 4096 || p.Total != 9000 || !p.HasMore || value != string([]rune(long)[512:512+4096]) {
		t.Errorf("unexpected page %d+%d of %d, more %t", p.Offset, p.Length, p.Total, p.HasMore)
	}
}

func writeInts(e *Encoder, n int) {
	e.BeginArray()
	for i := range n {
		e.Int(int64(i))
	}
	e.EndArray()
}

func TestCutArrayPointsAtTheDroppedTail(t *testing.T) {
	t.Parallel()
	store := NewStore()
	out := encode(t, nil, store, func(e *Encoder) { writeInts(e, MaxArrayItems+3) })
	kept := decode[[]any](t, []byte(out))
	if len(kept) != MaxArrayItems+1 {
		t.Fatalf("kept %d items", len(kept))
	}
	marker := kept[MaxArrayItems].(string)
	args := markerArgs(t, marker)
	if want := `[truncated 3 items; read_more {"id":"` + args.ID + `","offset":5000}]`; marker != want {
		t.Errorf("marker %s, want %s", marker, want)
	}
	args.Length = new(uint(2))
	raw, err := store.Page(args)
	if want := `{"value":[5000,5001],"offset":5000,"length":2,"total":5003,"has_more":true}`; err != nil || string(raw) != want {
		t.Errorf("page %s, %v; want %s", raw, err, want)
	}
}

func TestCapBoundaries(t *testing.T) {
	t.Parallel()
	store := NewStore()
	for name, write := range map[string]func(*Encoder){
		"string":           func(e *Encoder) { e.String(strings.Repeat("é", MaxCellChars)) },
		"escaped string":   func(e *Encoder) { e.String(strings.Repeat("\x00", MaxCellChars)) },
		"array":            func(e *Encoder) { writeInts(e, MaxArrayItems) },
		"masked container": func(e *Encoder) { e.Field("a"); writeInts(e, MaxArrayItems+1) },
	} {
		if out := encode(t, masking("a"), store, write); strings.Contains(out, "[truncated") {
			t.Errorf("%s at the limit was cut", name)
		}
	}
	if len(store.results) != 0 {
		t.Errorf("%d results stored although nothing was cut", len(store.results))
	}
}

func TestNestedCuts(t *testing.T) {
	t.Parallel()
	store := NewStore()
	long := strings.Repeat("x", 5000)
	out := encode(t, dropping("gone"), store, func(e *Encoder) {
		e.BeginObject()
		e.Key("a/b")
		e.BeginArray()
		for range MaxArrayItems + 2 {
			e.BeginObject()
			e.Key("gone")
			e.String(long)
			e.Key("c~d")
			e.Int(1)
			e.EndObject()
		}
		e.EndArray()
		e.Key("list")
		e.BeginArray()
		e.Field("gone")
		e.Int(1)
		e.String(long)
		for range MaxArrayItems - 1 {
			e.Int(0)
		}
		e.String(long)
		e.EndArray()
		e.EndObject()
	})
	list := decode[struct {
		List []any `json:"list"`
	}](t, []byte(out)).List
	if len(list) != MaxArrayItems+1 {
		t.Fatalf("list has %d items", len(list))
	}
	if args := markerArgs(t, list[0].(string)); args.Pointer != "/list/0" {
		t.Errorf("nested marker points at %s", args.Pointer)
	}
	tail := markerArgs(t, list[MaxArrayItems].(string))
	if tail.Pointer != "/list" || strings.Count(out, "[truncated") != 3 {
		t.Errorf("tail %+v, %d markers", tail, strings.Count(out, "[truncated"))
	}

	p := readPage(t, store, tail)
	again := markerArgs(t, decode[[]string](t, p.Value)[0])
	if again.ID != tail.ID || again.Pointer != "/list/5000" || again.Offset != 512 {
		t.Errorf("marker inside a page = %+v", again)
	}
	if rest := readPage(t, store, again); decode[string](t, rest.Value) != long[:4096] || rest.Total != 5000 {
		t.Errorf("page %d+%d of %d", rest.Offset, rest.Length, rest.Total)
	}

	escaped, err := store.Page(ReadMoreArgs{ID: tail.ID, Pointer: "/a~1b/0/c~0d"})
	if err != nil || string(escaped) != `{"value":1}` {
		t.Errorf("escaped pointer: %s, %v", escaped, err)
	}
}

func TestStoreHoldsOnlyRedactedData(t *testing.T) {
	t.Parallel()
	store := NewStore()
	secret := strings.Repeat("SECRET ", 2000)
	encode(t, masking(), store, func(e *Encoder) {
		if err := e.JSON(jsontext.Value(`{"a":["` + secret + `"]}`)); err != nil {
			t.Error(err)
		}
	})
	if stored := string(store.results[0].value); strings.Contains(stored, "SECRET") || !strings.Contains(stored, "[redacted]") {
		t.Errorf("stored %.100s", stored)
	}
}

func TestStoreEvictsOldestFirst(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ size, kept int }{
		"by count": {10, maxStoredResults},
		"by bytes": {maxStoredBytes / 4, 4},
		"one full": {maxStoredBytes, 1},
	} {
		store := NewStore()
		value := jsontext.Value(`"` + strings.Repeat("y", tt.size-2) + `"`)
		var ids []string
		for range tt.kept + 2 {
			ids = append(ids, store.insert(value))
		}
		for i, id := range ids {
			_, err := store.get(id)
			if kept := i >= 2; kept != (err == nil) {
				t.Errorf("%s: result %d: %v", name, i, err)
			}
		}
		if want := tt.kept * tt.size; store.bytes != want {
			t.Errorf("%s: accounted %d bytes, want %d", name, store.bytes, want)
		}
	}
}

func TestCutWithoutStoredResultHasNoArguments(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		store *Store
		size  int
	}{"no store": {nil, 9000}, "over budget": {NewStore(), maxStoredBytes}} {
		out := encode(t, nil, tt.store, func(e *Encoder) { e.String(strings.Repeat("w", tt.size)) })
		if want := fmt.Sprintf(`[truncated %d chars]"`, tt.size); !strings.HasSuffix(out, want) {
			t.Errorf("%s: %q", name, out[len(out)-60:])
		}
	}
}

func TestPageWindows(t *testing.T) {
	t.Parallel()
	store := NewStore()
	id := store.insert(jsontext.Value(`{"s":"a\né\u0000😀","list":[1,[2],"x"],"n":1.0,"o":{"k":null}}`))
	for _, tt := range []struct {
		pointer jsontext.Pointer
		offset  uint
		length  *uint
		want    string
	}{
		{"/s", 1, new(uint(3)), `{"value":"\né\u0000","offset":1,"length":3,"total":5,"has_more":true}`},
		{"/s", 4, nil, `{"value":"😀","offset":4,"length":1,"total":5,"has_more":false}`},
		{"/s", 99, nil, `{"value":"","offset":5,"length":0,"total":5,"has_more":false}`},
		{"/s", 0, new(uint(0)), `{"value":"a","offset":0,"length":1,"total":5,"has_more":true}`},
		{"/list", 1, new(uint(1)), `{"value":[[2]],"offset":1,"length":1,"total":3,"has_more":true}`},
		{"/list", 9, nil, `{"value":[],"offset":3,"length":0,"total":3,"has_more":false}`},
		{"/list/1", 0, nil, `{"value":[2],"offset":0,"length":1,"total":1,"has_more":false}`},
		{"/n", 0, nil, `{"value":1.0}`},
		{"/o", 5, nil, `{"value":{"k":null}}`},
	} {
		got, err := store.Page(ReadMoreArgs{ID: id, Pointer: tt.pointer, Offset: tt.offset, Length: tt.length})
		if err != nil || string(got) != tt.want {
			t.Errorf("%s+%d: got %s, %v\nwant %s", tt.pointer, tt.offset, got, err, tt.want)
		}
	}
}

func TestPageLengthLimits(t *testing.T) {
	t.Parallel()
	store := NewStore()
	text := store.insert(jsontext.Value(`"` + strings.Repeat("s", 9000) + `"`))
	array := store.insert(jsontext.Value("[" + strings.Repeat("0,", 5999) + "0]"))
	for _, tt := range []struct {
		id     string
		length *uint
		want   uint
	}{{text, nil, 4096}, {text, new(uint(9000)), 4096}, {array, nil, 1000}, {array, new(uint(9000)), 5000}} {
		if p := readPage(t, store, ReadMoreArgs{ID: tt.id, Length: tt.length}); p.Length != tt.want || !p.HasMore {
			t.Errorf("length %d, more %t; want %d", p.Length, p.HasMore, tt.want)
		}
	}
}

func TestPageErrorsNameThePointer(t *testing.T) {
	t.Parallel()
	store := NewStore()
	id := store.insert(jsontext.Value(`{"a":[1,2]}`))
	for _, tt := range []struct {
		id      string
		pointer jsontext.Pointer
		want    string
	}{
		{id, "/b", `pointer "/b": no key "b" at this level`},
		{id, "/a/x", `pointer "/a/x": "x" is not an array index`},
		{id, "/a/9", `pointer "/a/9": index 9 out of bounds`},
		{id, "/a/99999999999999999999", `pointer "/a/99999999999999999999": index 99999999999999999999 out of bounds`},
		{id, "/a/0/0", `pointer "/a/0/0": cannot descend into a scalar`},
		{id, "a", `pointer "a": not a JSON Pointer; it must be empty or start with "/"`},
		{"nope", "", `unknown or evicted result id "nope"; re-run the query that produced it`},
	} {
		if _, err := store.Page(ReadMoreArgs{ID: tt.id, Pointer: tt.pointer}); err == nil || err.Error() != tt.want {
			t.Errorf("got  %v\nwant %s", err, tt.want)
		}
	}
}

func TestStoreIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	store := NewStore()
	long := strings.Repeat("z", 9000)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			e := New(nil)
			defer e.Release()
			e.String(long)
			out, err := e.Finish(store)
			if err != nil {
				t.Error(err)
				return
			}
			args := markerArgs(t, decode[string](t, out))
			for range 20 {
				if p := readPage(t, store, args); p.Total != 9000 {
					t.Errorf("total %d", p.Total)
				}
			}
		})
	}
	wg.Wait()
}

func rebuild(t *testing.T, store *Store, value jsontext.Value) any {
	t.Helper()
	switch value.Kind() {
	case jsontext.KindString:
		text := decode[string](t, value)
		if !strings.Contains(text, "; "+ReadMoreTool+" ") {
			return text
		}
		args := markerArgs(t, text)
		var full strings.Builder
		full.WriteString(string([]rune(text)[:args.Offset]))
		for more := true; more; {
			p := readPage(t, store, args)
			full.WriteString(decode[string](t, p.Value))
			args.Offset, more = p.Offset+p.Length, p.HasMore
		}
		return full.String()
	case jsontext.KindBeginArray:
		full := []any{}
		for i, item := range decode[[]jsontext.Value](t, value) {
			if i < MaxArrayItems {
				full = append(full, rebuild(t, store, item))
				continue
			}
			args := markerArgs(t, decode[string](t, item))
			for more := true; more; {
				p := readPage(t, store, args)
				for _, item := range decode[[]jsontext.Value](t, p.Value) {
					full = append(full, rebuild(t, store, item))
				}
				args.Offset, more = p.Offset+p.Length, p.HasMore
			}
		}
		return full
	case jsontext.KindBeginObject:
		full := map[string]any{}
		for name, member := range decode[map[string]jsontext.Value](t, value) {
			full[name] = rebuild(t, store, member)
		}
		return full
	default:
		return decode[any](t, value)
	}
}

func FuzzPagingRebuildsTheValue(f *testing.F) {
	f.Add("é😀\n", "a/b~c", uint16(3000), uint16(5003), uint8(3))
	f.Add("x", "", uint16(4097), uint16(1), uint8(0))
	f.Add("\x00\u2028\"\\", "~1", uint16(9000), uint16(6001), uint8(7))
	f.Fuzz(func(t *testing.T, seed, key string, repeats, length uint16, every uint8) {
		if !utf8.ValidString(seed) || !utf8.ValidString(key) || len(seed) > 40 || strings.Contains(seed, ReadMoreTool) {
			t.Skip()
		}
		long := strings.Repeat(seed, int(repeats)%(10000/max(utf8.RuneCountInString(seed), 1)))
		list := make([]any, length%7000)
		for i := range list {
			list[i] = float64(i)
			if i%2400 == int(every) {
				list[i] = []any{long, map[string]any{key: long}}
			}
		}
		want := map[string]any{key: list, key + "text": long}
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		store := NewStore()
		out := encode(t, nil, store, func(e *Encoder) {
			if err := e.JSON(raw); err != nil {
				t.Fatal(err)
			}
		})
		if got := rebuild(t, store, jsontext.Value(out)); !reflect.DeepEqual(got, any(want)) {
			t.Errorf("rebuilt value differs for seed %q, key %q", seed, key)
		}
	})
}

func FuzzJSONKeepsValueAndOrder(f *testing.F) {
	for _, raw := range []string{
		`{"b":1,"a":[1.5,-0,null,true,"\u00e9\/"],"":{}}`, `[1e400,18446744073709551616,1E5]`, `{"a":1,"a":2}`,
		`{"columns":["a"],"rows":[[1]]}`, ` "x" `, `[`, `"\ud800"`,
	} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, r := range []Redactor{nil, fakeRedactor{}} {
			if r != nil && strings.Contains(string(raw), "SECRET") {
				continue
			}
			e := New(r)
			err := e.JSON(raw)
			if valid := jsontext.Value(raw).IsValid(jsontext.AllowDuplicateNames(true)); valid != (err == nil) {
				t.Fatalf("JSON(%q) = %v, valid %t", raw, err, valid)
			}
			if err != nil {
				e.Release()
				continue
			}
			out, err := e.Finish(nil)
			if err != nil {
				t.Fatal(err)
			}
			if jsontext.Value(raw).IsValid() && !strings.Contains(string(out), "[truncated") {
				if got, want := semantics(t, out), semantics(t, raw); !reflect.DeepEqual(got, want) {
					t.Errorf("JSON(%q) = %s", raw, out)
				}
			}
			e.Release()
		}
	})
}

func semantics(t *testing.T, raw []byte) []any {
	t.Helper()
	dec := jsontext.NewDecoder(strings.NewReader(string(raw)))
	var tokens []any
	for {
		token, err := dec.ReadToken()
		if err != nil {
			return tokens
		}
		if token.Kind() != jsontext.KindNumber {
			tokens = append(tokens, token.Kind(), token.String())
			continue
		}
		var v float64
		text := token.String()
		if json.Unmarshal([]byte(text), &v) != nil {
			tokens = append(tokens, text)
			continue
		}
		tokens = append(tokens, v)
	}
}
