package redis

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/pii"
	"github.com/stubbedev/ds-mcp/internal/result"
)

func newEncoder(mode config.PIIMode) *result.Encoder {
	if mode == "" {
		return result.New(nil)
	}
	return result.New(pii.New(config.PIIRules{Columns: config.DefaultPIIColumns, Detectors: config.Detectors, Mode: mode}))
}

func finish(t *testing.T, out *result.Encoder) string {
	t.Helper()
	defer out.Release()
	value, err := out.Finish(nil)
	if err != nil {
		t.Fatalf("finish the result: %v", err)
	}
	return string(value)
}

func wire(lines ...string) []byte { return []byte(strings.Join(lines, "\r\n") + "\r\n") }

func render(t *testing.T, line string, reply []byte, mode config.PIIMode) (string, error) {
	t.Helper()
	cmd := command(strings.Split(line, " "))
	out := newEncoder(mode)
	layout := cmd.layout()
	if out.Redacts() {
		layout = cmd.redactedLayout()
	}
	w := &writer{rest: reply, out: out, mode: mode}
	if err := layout(w); err != nil {
		out.Release()
		return "", err
	}
	if len(w.rest) > 0 {
		t.Errorf("%s leaves %q unread", line, w.rest)
	}
	return finish(t, out), nil
}

func TestReplyTypes(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		reply []byte
		want  string
	}{
		"status":             {wire("+OK"), `"OK"`},
		"integer":            {wire(":-42"), `-42`},
		"bulk":               {wire("$7", "a\r\nb\u00f8c"), "\"a\\r\\nb\u00f8c\""},
		"empty bulk":         {wire("$0", ""), `""`},
		"binary":             {wire("$2", "\xff\x00"), `"0xff00"`},
		"RESP2 nil bulk":     {wire("$-1"), `null`},
		"RESP2 nil array":    {wire("*-1"), `null`},
		"null":               {wire("_"), `null`},
		"array":              {wire("*3", ":1", "$1", "a", "*0"), `[1,"a",[]]`},
		"set":                {wire("~2", "+a", "+b"), `["a","b"]`},
		"map in reply order": {wire("%3", "+z", ":1", "+a", ":2", "+m", ":3"), `{"z":1,"a":2,"m":3}`},
		"scalar map keys":    {wire("%3", ":1", ":1", "#t", ":2", ",1.5", ":3"), `{"1":1,"true":2,"1.5":3}`},
		"double":             {wire("*2", ",1.5", ",2"), `[1.5,2.0]`},
		"special doubles":    {wire("*3", ",inf", ",-inf", ",nan"), `["inf","-inf","nan"]`},
		"boolean":            {wire("*2", "#t", "#f"), `[true,false]`},
		"big number":         {wire("(3492890328409238509324850943850943825024385"), `"3492890328409238509324850943850943825024385"`},
		"verbatim":           {wire("=15", "txt:Some string"), `"Some string"`},
		"nested errors":      {wire("*2", "-ERR bad", "!9", "ERR a\r\nbc"), `["error: ERR bad","error: ERR a\r\nbc"]`},
		"attribute":          {wire("*2", "|1", "+ttl", "*2", ":1", "%1", "+a", ":2", "$1", "a", ":5"), `["a",5]`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := render(t, "GET k", tc.reply, "")
			if err != nil || got != tc.want {
				t.Errorf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestBrokenReplies(t *testing.T) {
	t.Parallel()

	for name, reply := range map[string][]byte{
		"empty":            nil,
		"no line end":      []byte(":1"),
		"short bulk":       []byte("$5\r\nab\r\n"),
		"short array":      wire("*2", ":1"),
		"bad length":       wire("$x", "a"),
		"bad integer":      wire(":x"),
		"unknown type":     wire("@1"),
		"aggregate as key": wire("%1", "*1", ":1", ":1"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got, err := render(t, "GET k", reply, ""); err == nil {
				t.Errorf("got %s, want an error", got)
			}
		})
	}
}

func TestFieldNamesComeFromTheCommand(t *testing.T) {
	t.Parallel()

	reply := func(before []string, after ...string) []byte {
		return wire(slices.Concat(before, []string{"$7", "hunter2"}, after)...)
	}
	tests := map[string]struct {
		line    string
		reply   []byte
		redact  string
		dropped string
	}{
		"HGET":                      {"hget u password", reply(nil), `"[redacted]"`, `null`},
		"HGET of nothing":           {"HGET u password", wire("_"), `null`, `null`},
		"HGET of another field":     {"HGET u age", wire("$1", "3"), `"3"`, `"3"`},
		"HMGET":                     {"HMGET u password age", reply([]string{"*2"}, "$1", "3"), `["[redacted]","3"]`, `[null,"3"]`},
		"HGETALL":                   {"HGETALL u", reply([]string{"%2", "$8", "password"}, "$3", "age", "$1", "3"), `{"password":"[redacted]","age":"3"}`, `{"age":"3"}`},
		"HGETALL on RESP2":          {"HGETALL u", reply([]string{"*4", "$8", "password"}, "$3", "age", "$1", "3"), `{"password":"[redacted]","age":"3"}`, `{"age":"3"}`},
		"HVALS":                     {"HVALS u", reply([]string{"%2", "$8", "password"}, "$3", "age", "$1", "3"), `["[redacted]","3"]`, `["3"]`},
		"HVALS on RESP2":            {"HVALS u", reply([]string{"*4", "$8", "password"}, "$3", "age", "$1", "3"), `["[redacted]","3"]`, `["3"]`},
		"HSCAN":                     {"HSCAN u 0", reply([]string{"*2", "$1", "0", "*4", "$8", "password"}, "$3", "age", "$1", "3"), `["0",["password","[redacted]","age","3"]]`, `["0",["age","3"]]`},
		"HSCAN for a pattern":       {"HSCAN u 0 MATCH novalues", reply([]string{"*2", "$1", "0", "*2", "$8", "password"}), `["0",["password","[redacted]"]]`, `["0",[]]`},
		"HSCAN without values":      {"HSCAN u 0 NOVALUES", wire("*2", "$1", "0", "*2", "$8", "password", "$3", "age"), `["0",["password","age"]]`, `["0",["password","age"]]`},
		"HRANDFIELD":                {"HRANDFIELD u 2 WITHVALUES", reply([]string{"*2", "*2", "$8", "password"}, "*2", "$3", "age", "$1", "3"), `[["password","[redacted]"],["age","3"]]`, `[["age","3"]]`},
		"HRANDFIELD on RESP2":       {"HRANDFIELD u 1 WITHVALUES", reply([]string{"*2", "$8", "password"}), `["password","[redacted]"]`, `[]`},
		"HRANDFIELD of nothing":     {"HRANDFIELD u 1 WITHVALUES", wire("*0"), `[]`, `[]`},
		"HRANDFIELD without values": {"HRANDFIELD u 2", wire("*1", "$8", "password"), `["password"]`, `["password"]`},
		"HINCRBY":                   {"HINCRBY u phone 1", wire(":12"), `"[redacted]"`, `null`},
		"HGETDEL":                   {"HGETDEL fields FIELDS 2 age password", reply([]string{"*2", "$1", "3"}), `["3","[redacted]"]`, `["3",null]`},
		"HGETEX":                    {"HGETEX u EX 10 FIELDS 1 password", reply([]string{"*1"}), `["[redacted]"]`, `[null]`},
		"SORT":                      {"SORT_RO get BY get GET # GET u:*->password", reply([]string{"*4", "$1", "1"}, "$1", "2", "_"), `["1","[redacted]","2",null]`, `["1",null,"2",null]`},
		"XRANGE":                    {"XRANGE s - +", reply([]string{"*1", "*2", "$3", "1-1", "*4", "$8", "password"}, "$3", "age", "$1", "3"), `[["1-1",["password","[redacted]","age","3"]]]`, `[["1-1",["age","3"]]]`},
		"XREAD":                     {"XREAD STREAMS s 0", reply([]string{"%1", "$1", "s", "*1", "*2", "$3", "1-1", "*2", "$8", "password"}), `{"s":[["1-1",["password","[redacted]"]]]}`, `{"s":[["1-1",[]]]}`},
		"XREAD on RESP2":            {"XREAD STREAMS 1-1 0", reply([]string{"*1", "*2", "$3", "1-1", "*1", "*2", "$3", "1-1", "*2", "$8", "password"}), `[["1-1",[["1-1",["password","[redacted]"]]]]]`, `[["1-1",[["1-1",[]]]]]`},
		"XAUTOCLAIM":                {"XAUTOCLAIM s g c 0 0", reply([]string{"*3", "$3", "0-0", "*1", "*2", "$3", "1-1", "*2", "$8", "password"}, "*0"), `["0-0",[["1-1",["password","[redacted]"]]],[]]`, `["0-0",[["1-1",[]]],[]]`},
		"XINFO":                     {"XINFO STREAM s", reply([]string{"%1", "$11", "first-entry", "*2", "$3", "1-1", "*2", "$8", "password"}), `{"first-entry":["1-1",["password","[redacted]"]]}`, `{"first-entry":["1-1",[]]}`},
		"CONFIG GET":                {"CONFIG GET *", reply([]string{"%1", "$21", "tls-key-file-password"}), `{"tls-key-file-password":"[redacted]"}`, `{}`},
		"CONFIG GET requirepass":    {"CONFIG GET requirepass", reply([]string{"%1", "$11", "requirepass"}), `{"requirepass":"[redacted]"}`, `{}`},
		"JSON.GET":                  {"JSON.GET d", wire("$32", `{"password":"hunter2","age":300}`), `{"password":"[redacted]","age":300}`, `{"age":300}`},
		"JSON.GET of a path":        {"JSON.GET d $.password", wire("$11", `["hunter2"]`), `"[redacted]"`, `null`},
		"JSON.MGET":                 {"JSON.MGET password d $.age", wire("*2", "_", "$3", `[3]`), `[null,[3]]`, `[null,[3]]`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for mode, want := range map[config.PIIMode]string{config.PIIRedact: tc.redact, config.PIIDrop: tc.dropped} {
				got, err := render(t, tc.line, tc.reply, mode)
				if err != nil || got != want {
					t.Errorf("%s: got %s, %v; want %s", mode, got, err, want)
				}
			}
		})
	}
}

func TestReplyShapeWithoutRedaction(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		line  string
		reply []byte
		want  string
	}{
		"HGETALL on RESP2 is an object": {"HGETALL u", wire("*2", "$1", "a", "$1", "b"), `{"a":"b"}`},
		"CONFIG GET on RESP2":           {"config get x", wire("*2", "$1", "a", "$1", "b"), `{"a":"b"}`},
		"JSON.GET stays text":           {"JSON.GET d", wire("$7", `{"a":1}`), `"{\"a\":1}"`},
		"XRANGE":                        {"XRANGE s - +", wire("*1", "*2", "$3", "1-1", "*2", "$1", "k", "$1", "v"), `[["1-1",["k","v"]]]`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := render(t, tc.line, tc.reply, "")
			if err != nil || got != tc.want {
				t.Errorf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestReplyBuffer(t *testing.T) {
	t.Parallel()

	text := strings.Repeat("0123456789", 1000)
	var b replyBuffer
	if _, err := b.Write([]byte("head")); err != nil {
		t.Fatal(err)
	}
	if n, err := io.CopyN(&b, strings.NewReader(text+"tail"), int64(len(text))); err != nil || n != int64(len(text)) {
		t.Fatalf("CopyN = %d, %v", n, err)
	}
	if want := "head" + text; string(b.data) != want {
		t.Errorf("buffer holds %d bytes, want %d", len(b.data), len(want))
	}

	full := replyBuffer{data: make([]byte, maxReplyBytes)}
	if _, err := full.Write([]byte("x")); !errors.Is(err, errReplyTooLarge) {
		t.Errorf("Write past the limit = %v", err)
	}
	if _, err := io.Copy(&full, bytes.NewReader([]byte("x"))); !errors.Is(err, errReplyTooLarge) {
		t.Errorf("ReadFrom past the limit = %v", err)
	}
}
