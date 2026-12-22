//go:build parity

package parity

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	issueMarker = 39

	codeInvalidParams = -32602
)

// schemaNode is the part of a JSON Schema a client acts on.
type schemaNode struct {
	Type       any                   `json:"type"`
	Properties map[string]schemaNode `json:"properties"`
	Required   []string              `json:"required"`
}

// baseType drops the "null" that marks an optional argument in some schema generators.
func (n schemaNode) baseType() string {
	switch t := n.Type.(type) {
	case string:
		return t
	case []any:
		var kept []string
		for _, name := range t {
			if name != "null" {
				kept = append(kept, fmt.Sprint(name))
			}
		}
		return strings.Join(kept, "|")
	default:
		return ""
	}
}

type toolSpec struct {
	arguments   map[string]string
	required    []string
	readOnly    bool
	destructive bool
}

var toolSpecs = map[string]toolSpec{
	toolListSources: {readOnly: true},
	toolPing:        {arguments: map[string]string{"source": "string"}, required: []string{"source"}, readOnly: true},
	toolSchema: {
		arguments: map[string]string{"source": "string", "database": "string", "table": "string"},
		required:  []string{"source"}, readOnly: true,
	},
	toolQuery: {
		arguments: map[string]string{"source": "string", "query": "", "database": "string", "limit": "integer"},
		required:  []string{"query", "source"}, readOnly: true,
	},
	toolExecute: {
		arguments: map[string]string{"source": "string", "query": "", "database": "string"},
		required:  []string{"query", "source"}, destructive: true,
	},
	toolReadMore: {
		arguments: map[string]string{"id": "string", "pointer": "string", "offset": "integer", "length": "integer"},
		required:  []string{"id"}, readOnly: true,
	},
}

type listedTool struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	InputSchema schemaNode `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint    bool  `json:"readOnlyHint"`
		DestructiveHint *bool `json:"destructiveHint"`
	} `json:"annotations"`
}

func (l listedTool) matches(want toolSpec) error {
	arguments := map[string]string{}
	for name, node := range l.InputSchema.Properties {
		arguments[name] = node.baseType()
	}
	if len(arguments) != len(want.arguments) || !maps.Equal(arguments, want.arguments) && len(want.arguments) > 0 {
		return mismatchf("arguments are %v, want %v", arguments, want.arguments)
	}
	if required := slices.Sorted(slices.Values(l.InputSchema.Required)); !slices.Equal(required, want.required) {
		return mismatchf("required arguments are %q, want %q", required, want.required)
	}
	if l.InputSchema.baseType() != "object" || l.Description == "" {
		return mismatchf("want an object schema and a description, got %+v", l)
	}
	if l.Annotations.ReadOnlyHint != want.readOnly {
		return mismatchf("readOnlyHint is %t, want %t", l.Annotations.ReadOnlyHint, want.readOnly)
	}
	if hint := l.Annotations.DestructiveHint; want.destructive && (hint == nil || !*hint) {
		return mismatchf("destructiveHint is not set")
	}
	return nil
}

func TestTools(t *testing.T) {
	t.Parallel()
	s := startConfigured(t, sources(object{"db": sqliteSource(emptyDatabase(t))}))
	result, err := s.request(methodToolsList, object{})
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(result, &listed); err != nil {
		t.Fatal(err)
	}
	byName := map[string]listedTool{}
	for _, tool := range listed.Tools {
		byName[tool.Name] = tool
	}
	if got, want := slices.Sorted(maps.Keys(byName)), slices.Sorted(maps.Keys(toolSpecs)); !slices.Equal(got, want) {
		t.Errorf("tools are %q, want %q", got, want)
	}
	for name, want := range toolSpecs {
		runChecks(t, check{name: name, run: func() error { return byName[name].matches(want) }})
	}
	db := object{"source": "db"}
	runChecks(
		t,
		s.refuses("a missing argument is an error result", toolPing, object{}, "source"),
		s.refuses("an argument of the wrong type is an error result", toolPing, object{"source": 1}),
		s.refuses("a negative limit is an error result", toolQuery, with(onSource("db", "SELECT 1"), "limit", -1)),
		s.refuses("an unknown source names the known ones", toolQuery, onSource("missing", "SELECT 1"), "unknown source", "missing", "db"),
		s.refuses("an unknown argument is an error", toolPing, with(db, "sauce", "db")).forIssue(issueMarker),
		check{name: "an unknown tool is a protocol error", run: func() error {
			_, err := s.request(methodToolsCall, object{"name": "list_tables", "arguments": object{}})
			return protocolError(err, codeInvalidParams)
		}},
	)
}

func protocolError(err error, code int) error {
	if err == nil {
		return mismatchf("the request succeeded, want protocol error %d", code)
	}
	protocol, ok := errors.AsType[*rpcError](err)
	if !ok {
		return err
	}
	if protocol.Code != code {
		return mismatchf("got %v, want code %d", protocol, code)
	}
	return nil
}

func TestResources(t *testing.T) {
	t.Parallel()
	database := object{"path": emptyDatabase(t), "engine": engineSQLite}
	s := startConfigured(t, sources(object{"db": database, "masked": with(database, "pii", true)}))
	if _, err := s.succeed(toolExecute, onSource("db", "CREATE TABLE widgets (id INTEGER)")); err != nil {
		t.Fatal(err)
	}
	runChecks(
		t,
		check{name: methodResourcesList, run: func() error {
			result, err := s.request(methodResourcesList, object{})
			if err != nil {
				return err
			}
			entry := func(name string) string {
				return fmt.Sprintf(`{"uri":"ds://%s/schema","name":"%s-schema","description":"Schema overview of source \"%s\" (sqlite)","mimeType":"application/json"}`, name, name, name)
			}
			return matchMembers(result, "resources", "["+entry("db")+","+entry("masked")+"]")
		}},
		check{name: methodResourcesRead, run: func() error {
			result, err := s.request(methodResourcesRead, object{"uri": "ds://db/schema"})
			if err != nil {
				return err
			}
			var read struct {
				Contents []struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"contents"`
			}
			if err := json.Unmarshal(result, &read); err != nil {
				return err
			}
			if len(read.Contents) != 1 || read.Contents[0].URI != "ds://db/schema" {
				return mismatchf("want one content of ds://db/schema: %s", result)
			}
			return matchJSON(read.Contents[0].Text, `{"engine":"sqlite","tables":`+cell("name", `"widgets"`)+`}`)
		}},
		check{name: "resources/read of an unknown source", run: func() error {
			_, err := s.request(methodResourcesRead, object{"uri": "ds://nope/schema"})
			return anyProtocolError(err)
		}},
		check{name: "resources/read of an unknown scheme", run: func() error {
			_, err := s.request(methodResourcesRead, object{"uri": "http://db/schema"})
			return anyProtocolError(err)
		}},
	)
}

func anyProtocolError(err error) error {
	if err == nil {
		return mismatchf("the request succeeded, want a protocol error")
	}
	if _, ok := errors.AsType[*rpcError](err); !ok {
		return err
	}
	return nil
}

func matchMembers(result []byte, member, golden string) error {
	decoded, err := decode(string(result))
	if err != nil {
		return err
	}
	want, err := decode(golden)
	if err != nil {
		return err
	}
	if err := compare("/"+member, decoded.(object)[member], want); err != nil {
		return mismatchf("%v in %s", err, result)
	}
	return nil
}

type marker struct {
	shown     string
	note      string
	arguments object
}

// parseMarker splits "prefix[truncated N chars; read_more {...}]".
func parseMarker(text string) (marker, error) {
	shown, rest, found := strings.Cut(text, "[truncated ")
	note, call, hasCall := strings.Cut(strings.TrimSuffix(rest, "]"), "; "+toolReadMore+" ")
	if !found || !hasCall {
		return marker{}, mismatchf("no read_more marker in %.700q", text)
	}
	var arguments object
	if err := json.Unmarshal([]byte(call), &arguments); err != nil {
		return marker{}, mismatchf("the marker arguments are not JSON: %q", call)
	}
	return marker{shown: shown, note: note, arguments: arguments}, nil
}

// page builds a read_more call from the marker's values under the names the tool declares.
func (m marker) page(offset int) object {
	pointer, named := m.arguments["pointer"]
	if !named {
		pointer = m.arguments["ptr"]
	}
	return object{"id": m.arguments["id"], "pointer": pointer, "offset": offset}
}

func (s *session) truncatedCell(sql string, pick func(rows []any) any) (marker, error) {
	text, err := s.succeed(toolQuery, with(onSource("db", sql), "limit", 10000))
	if err != nil {
		return marker{}, err
	}
	decoded, err := decode(text)
	if err != nil {
		return marker{}, err
	}
	cut, ok := pick(decoded.(object)["rows"].([]any)).(string)
	if !ok {
		return marker{}, mismatchf("nothing was truncated in %.700s", text)
	}
	return parseMarker(cut)
}

func firstCell(rows []any) any { return rows[0].([]any)[0] }

func lastRow(rows []any) any { return rows[len(rows)-1] }

const countTo = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < %d) SELECT x FROM c"

func TestReadMore(t *testing.T) {
	t.Parallel()
	config := sources(object{"db": sqliteSource(emptyDatabase(t))})
	s := startConfigured(t, config)
	for _, sql := range []string{
		"CREATE TABLE big (blob TEXT)",
		fmt.Sprintf("INSERT INTO big VALUES ('%s%s')", strings.Repeat("a", 6000), strings.Repeat("ø", 6000)),
		"CREATE TABLE edge (blob TEXT)",
		fmt.Sprintf("INSERT INTO edge VALUES ('%s')", strings.Repeat("ø", 4096)),
	} {
		if _, err := s.succeed(toolExecute, onSource("db", sql)); err != nil {
			t.Fatal(err)
		}
	}
	text, err := s.truncatedCell("SELECT blob FROM big", firstCell)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.truncatedCell(fmt.Sprintf(countTo, 5003), lastRow)
	if err != nil {
		t.Fatal(err)
	}
	window := func(value string, offset, length, total int, more bool) string {
		return fmt.Sprintf(`{"value":%s,"offset":%d,"length":%d,"total":%d,"has_more":%t}`, value, offset, length, total, more)
	}
	quoted := func(a, o int) string { return `"` + strings.Repeat("a", a) + strings.Repeat("ø", o) + `"` }
	runChecks(
		t,
		check{name: "a long string keeps a prefix and counts characters", run: func() error {
			if text.shown != strings.Repeat("a", 512) || text.note != "12000 chars" {
				return mismatchf("shown %d characters, note %q", len(text.shown), text.note)
			}
			return nil
		}},
		check{name: "a long array keeps 5000 items", run: func() error {
			if rows.note != "3 items" {
				return mismatchf("note %q", rows.note)
			}
			return nil
		}},
		s.expects("4096 characters are not cut", toolQuery, onSource("db", "SELECT blob FROM edge"), cell("blob", quoted(0, 4096))),
		s.expects("the first page of a string", toolReadMore, text.page(512), window(quoted(4096, 0), 512, 4096, 12000, true)),
		s.expects("a page across multi-byte characters", toolReadMore, text.page(4608), window(quoted(1392, 2704), 4608, 4096, 12000, true)),
		s.expects("the last page", toolReadMore, text.page(11990), window(quoted(0, 10), 11990, 10, 12000, false)),
		s.expects("a page past the end", toolReadMore, text.page(99999), window(`""`, 12000, 0, 12000, false)),
		s.expects("a page of a chosen length", toolReadMore, with(text.page(5999), "length", 2), window(quoted(1, 1), 5999, 2, 12000, true)),
		s.expects("the rest of an array", toolReadMore, rows.page(5000), window("[[5001],[5002],[5003]]", 5000, 3, 5003, false)),
		s.expects("a scalar", toolReadMore, with(rows.page(0), "pointer", "/row_count"), `{"value":5003}`),
		s.refuses("a pointer to nothing", toolReadMore, with(text.page(0), "pointer", "/rows/9/0")),
		s.refuses("an unknown id", toolReadMore, object{"id": "000000000000"}, "000000000000"),
		s.expects("the arguments of the marker, verbatim", toolReadMore, text.arguments, window(quoted(4096, 0), 512, 4096, 12000, true)).forIssue(issueMarker),
		s.refuses("unknown arguments", toolReadMore, object{"id": text.arguments["id"], "ptr": "/rows/0/0", "off": 512}).forIssue(issueMarker),
	)
	stranger := startConfigured(t, config)
	runChecks(t, stranger.refuses("ids of another process", toolReadMore, text.page(0)))
}

func TestLimits(t *testing.T) {
	t.Parallel()
	s := startConfigured(t, sources(object{"db": sqliteSource(emptyDatabase(t))}))
	counts := func(name string, args object, rows int, truncated bool) check {
		return check{name: name, run: func() error {
			text, err := s.succeed(toolQuery, args)
			if err != nil {
				return err
			}
			decoded, err := decode(text)
			if err != nil {
				return err
			}
			answer := decoded.(object)
			if answer["row_count"] != number(strconv.Itoa(rows)) || answer["truncated"] != truncated {
				return mismatchf("row_count %v, truncated %v; want %d, %t", answer["row_count"], answer["truncated"], rows, truncated)
			}
			return nil
		}}
	}
	count := func(n int) object { return onSource("db", fmt.Sprintf(countTo, n)) }
	runChecks(
		t,
		counts("1000 rows by default", count(1001), 1000, true),
		counts("exactly the default", count(1000), 1000, false),
		counts("a higher limit", with(count(1001), "limit", 2000), 1001, false),
		counts("never more than 10000", with(count(10001), "limit", 20000), 10000, true),
	)
}

func TestPIIRules(t *testing.T) {
	t.Parallel()
	path := emptyDatabase(t)
	masked := func(rules any) object { return with(sqliteSource(path), "pii", rules) }
	s := startConfigured(t, sources(object{
		"plain":     sqliteSource(path),
		"off":       masked(false),
		"short":     masked(true),
		"qualified": masked(object{"columns": []string{"users.note"}, "values": []string{}, "mode": "drop"}),
		"iban":      masked(object{"columns": []string{}, "values": []string{"iban"}}),
		"glob":      masked(object{"columns": []string{"E*L"}, "values": []string{}, "mode": "hash"}),
	}))
	for _, sql := range []string{
		"CREATE TABLE users (id INTEGER, email TEXT, note TEXT)",
		"CREATE TABLE tickets (note TEXT)",
		"INSERT INTO tickets VALUES ('kept')",
		"INSERT INTO users VALUES (1, 'a@b.co', 'hi'), (2, NULL, '" + noteWithPII + "')",
	} {
		if _, err := s.succeed(toolExecute, onSource("plain", sql)); err != nil {
			t.Fatal(err)
		}
	}
	const sql = "SELECT id, email, note FROM users ORDER BY id"
	columns := `["id","email","note"]`
	untouched := tabular(columns, `[[1,"a@b.co","hi"],[2,null,"`+noteWithPII+`"]]`, 2, false)
	checks := []check{
		s.expects("without rules", toolQuery, onSource("plain", sql), untouched),
		s.expects("switched off", toolQuery, onSource("off", sql), untouched),
		s.expects("a detector that finds nothing", toolQuery, onSource("iban", sql), untouched),
		s.expects("a glob in another case", toolQuery, onSource("glob", sql), tabular(columns, `[[1,"`+hashedEmail+`","hi"],[2,null,"`+noteWithPII+`"]]`, 2, false)),
		s.expects("a qualified column", toolQuery, onSource("qualified", sql), tabular(`["id","email"]`, `[[1,"a@b.co"],[2,null]]`, 2, false)),
		s.expects("a qualified column in a subquery", toolQuery, onSource("qualified", "SELECT note FROM (SELECT note FROM users WHERE id = 1) x"), tabular("[]", "[[]]", 1, false)),
		s.expects("a qualified column of another table", toolQuery, onSource("qualified", "SELECT note FROM tickets"), cell("note", `"kept"`)),
	}
	for _, d := range []struct{ name, text, want string }{
		{"email", "chased a@b.co, ok", "chased [redacted], ok"},
		{"credit card", "card 4242 4242 4242 4242.", "card [redacted]."},
		{"credit card that fails its check digit", "4242424242424241", "4242424242424241"},
		{"iban", "to DE89 3704 0044 0532 0130 00 now", "to [redacted] now"},
		{"iban that fails its check digits", "DE88370400440532013000", "DE88370400440532013000"},
		{"ssn", "ssn 123-45-6789", "ssn [redacted]"},
		{"ssn of an unused block", "000-45-6789", "000-45-6789"},
		{"bare digits", "123456789", "123456789"},
		{"phone", "+45 12 34 56 78", "[redacted]"},
		{"local phone", "12 34 56 78", "12 34 56 78"},
		{"jwt", "x eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl", "x [redacted]"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----", "[redacted]"},
		{"aws key", "AKIAIOSFODNN7EXAMPLE", "[redacted]"},
	} {
		checks = append(checks, s.expects("detects "+d.name, toolQuery, onSource("short", "SELECT '"+d.text+"' AS x"), cell("x", `"`+d.want+`"`)))
	}
	runChecks(t, checks...)
}

func TestSQLiteFile(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing.db")
	s := startConfigured(t, sources(object{"missing": sqliteSource(missing), "dsn": object{"engine": engineSQLite, "dsn": "sqlite://" + emptyDatabase(t)}}))
	runChecks(
		t,
		s.refuses("a missing file is not created", toolPing, object{"source": "missing"}),
		s.expects("a DSN", toolPing, object{"source": "dsn"}, pinged),
	)
}
