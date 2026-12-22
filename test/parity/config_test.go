//go:build parity

package parity

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	issueDotenv = 42

	settleDeadline = 5 * time.Second
)

func mustDir(t *testing.T, elements ...string) string {
	t.Helper()
	dir := filepath.Join(elements...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// lists checks which sources a client sees, by name.
func (s *session) lists(names ...string) error {
	text, err := s.succeed(toolListSources, object{})
	if err != nil {
		return err
	}
	var listing struct {
		Sources []struct {
			Name string `json:"name"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(text), &listing); err != nil {
		return err
	}
	var got []string
	for _, source := range listing.Sources {
		got = append(got, source.Name)
	}
	if !slices.Equal(got, names) {
		return mismatchf("sources are %q, want %q", got, names)
	}
	return nil
}

func named(names ...string) object {
	all := object{}
	for _, name := range names {
		all[name] = object{"engine": engineSQLite, "path": name + ".db"}
	}
	return sources(all)
}

func TestConfigDiscovery(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	writeJSON(t, filepath.Join(workspace, workspaceConfig), named("project"))
	nested := mustDir(t, workspace, "src", "deep")
	home := t.TempDir()
	writeJSON(t, filepath.Join(mustDir(t, home, ".config", configDir), configFile), named("global"))
	xdg := t.TempDir()
	writeJSON(t, filepath.Join(mustDir(t, xdg, configDir), configFile), named("xdg"))
	flagged, fromEnv := writeConfig(t, named("flagged")), writeConfig(t, named("from_env"))

	for _, tc := range []struct {
		name  string
		start launch
		want  []string
	}{
		{"the workspace is the working directory", serve().in(workspace), []string{"project"}},
		{"the workspace is above the working directory", serve().in(nested), []string{"project"}},
		{"the workspace beats --config", serve(flagConfig, flagged).in(workspace), []string{"project"}},
		{"~/.config", serve().withEnv(map[string]string{envHome: home}), []string{"global"}},
		{"XDG_CONFIG_HOME beats ~/.config", serve().withEnv(map[string]string{envHome: home, envConfigHome: xdg}), []string{"xdg"}},
		{"--config beats the global file", serve(flagConfig, flagged).withEnv(map[string]string{envHome: home}), []string{"flagged"}},
		{flagConfigShort, serve(flagConfigShort, flagged), []string{"flagged"}},
		{envConfig, serve().withEnv(map[string]string{envHome: home, envConfig: fromEnv}), []string{"from_env"}},
		{"--config beats DS_MCP_CONFIG", serve(flagConfig, flagged).withEnv(map[string]string{envConfig: fromEnv}), []string{"flagged"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := startStdio(t, tc.start, nil).lists(tc.want...); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("without any config", func(t *testing.T) {
		t.Parallel()
		s := startStdio(t, serve(), nil)
		runChecks(
			t,
			s.refuses("list_sources", toolListSources, object{}, "no sources configured", workspaceConfig),
			s.refuses("query", toolQuery, onSource("db", "SELECT 1"), "no sources configured"),
		)
	})
	t.Run("the client's roots beat the working directory", func(t *testing.T) {
		t.Parallel()
		other := t.TempDir()
		writeJSON(t, filepath.Join(other, workspaceConfig), named("rooted"))
		client := newWorkspace(t.TempDir(), other)
		s := startStdio(t, serve().in(workspace), client)
		runChecks(
			t,
			check{name: "first root with a config", run: func() error { return s.lists("rooted") }},
			check{name: "after roots/list_changed", run: func() error {
				client.move(nested, workspace)
				if err := s.notify(outgoing{JSONRPC: jsonrpcVersion, Method: methodRootsChanged}); err != nil {
					return err
				}
				return eventually(func() error { return s.lists("project") })
			}},
		)
	})
	t.Run("an edited workspace config", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := writeJSON(t, filepath.Join(dir, workspaceConfig), named("one"))
		s := startStdio(t, serve().in(dir), nil)
		runChecks(
			t,
			check{name: "before", run: func() error { return s.lists("one") }},
			check{name: "is picked up on the next call", run: func() error {
				writeJSON(t, path, named("one", "two"))
				return s.lists("one", "two")
			}},
			check{name: "is an error result when it is broken", run: func() error {
				writeFile(t, path, "{")
				return s.refuse(toolListSources, object{}, workspaceConfig)
			}},
		)
	})
}

// eventually retries because a notification has no answer to wait for.
func eventually(attempt func() error) error {
	err := attempt()
	for deadline := time.Now().Add(settleDeadline); err != nil && time.Now().Before(deadline); err = attempt() {
		time.Sleep(pollInterval)
	}
	return err
}

func TestConfigValidation(t *testing.T) {
	t.Parallel()
	one := func(source string) string { return `{"sources":{"s":` + source + `}}` }
	for _, tc := range []struct {
		name, config string
		mentions     []string
	}{
		{"not JSON", "{", nil},
		{"unknown top-level field", `{"sources":{"s":{"engine":"mysql"}},"nope":1}`, []string{"nope"}},
		{"unknown source field", one(`{"engine":"mysql","hots":"x"}`), []string{"hots"}},
		{"unknown pii field", one(`{"engine":"mysql","pii":{"colums":[]}}`), nil},
		{"unknown http field", `{"sources":{"s":{"engine":"mysql"}},"http":{"port":1}}`, []string{"port"}},
		{"no sources", `{"sources":{}}`, []string{"sources"}},
		{"missing engine", one(`{"host":"x"}`), []string{"engine"}},
		{"unknown engine", one(`{"engine":"duckdb"}`), []string{"duckdb"}},
		{"engine in another case", one(`{"engine":"MySQL"}`), []string{"MySQL"}},
		{"dsn and host", one(`{"engine":"mysql","dsn":"mysql://x","host":"y"}`), []string{"dsn", "host"}},
		{"path outside sqlite", one(`{"engine":"mysql","path":"x.db"}`), []string{"path"}},
		{"sqlite without a path", one(`{"engine":"sqlite"}`), []string{"path"}},
		{"sqlite with ssh", one(`{"engine":"sqlite","path":"x","ssh":{"host":"b","user":"u"}}`), []string{"ssh"}},
		{"sqlite with docker", one(`{"engine":"sqlite","path":"x","docker":{"container":"c"}}`), []string{"docker"}},
		{"ssh and docker", one(`{"engine":"mysql","ssh":{"host":"b","user":"u"},"docker":{"container":"c"}}`), []string{"ssh", "docker"}},
		{"ssh without a user", one(`{"engine":"mysql","ssh":{"host":"b"}}`), []string{"user"}},
		{"default_database outside mongodb", one(`{"engine":"mysql","default_database":"x"}`), []string{"default_database"}},
		{"api_key outside the REST engines", one(`{"engine":"mysql","api_key":"x"}`), []string{"api_key"}},
		{"unknown pii detector", one(`{"engine":"mysql","pii":{"values":["nope"]}}`), []string{"nope", "credit_card"}},
		{"unknown pii mode", one(`{"engine":"mysql","pii":{"mode":"nope"}}`), nil},
		{"port out of range", one(`{"engine":"mysql","port":65536}`), nil},
		{"unset variable", one(`{"engine":"mysql","password":"${PARITY_UNSET}"}`), []string{"PARITY_UNSET", "password"}},
		{"unterminated variable", one(`{"engine":"mysql","password":"${PARITY"}`), []string{"password"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rejects(t, serve(flagConfig, writeFile(t, filepath.Join(t.TempDir(), configFile), tc.config)), tc.mentions...)
		})
	}
	t.Run("missing file", func(t *testing.T) {
		t.Parallel()
		rejects(t, serve(flagConfig, filepath.Join(t.TempDir(), "missing.json")), "missing.json")
	})
	t.Run("a secret stays out of the error", func(t *testing.T) {
		t.Parallel()
		config := writeFile(t, filepath.Join(t.TempDir(), configFile), one(`{"engine":"mysql","password":"hunter2","path":"x"}`))
		if got := runToExit(t, serve(flagConfig, config)); strings.Contains(got.stderr, "hunter2") {
			t.Fatalf("the error leaks the password: %s", got.stderr)
		}
	})
}

func rejects(t *testing.T, l launch, mentions ...string) {
	t.Helper()
	got := runToExit(t, l)
	if got.code == 0 {
		t.Fatalf("exit code 0, want a failure; stderr: %s", got.stderr)
	}
	for _, mention := range mentions {
		if !strings.Contains(got.stderr, mention) {
			t.Errorf("the error does not mention %q: %s", mention, got.stderr)
		}
	}
	if got.stdout != "" {
		t.Errorf("stdout belongs to the protocol but got %q", got.stdout)
	}
}

func TestFlags(t *testing.T) {
	t.Parallel()
	t.Run(flagVersion, func(t *testing.T) {
		t.Parallel()
		got := runToExit(t, launch{args: []string{flagVersion}})
		if got.code != 0 || !regexp.MustCompile(`^ds-mcp \d+\.\d+\.\d+\S*\n$`).MatchString(got.stdout) {
			t.Fatalf("got exit code %d and %q", got.code, got.stdout)
		}
	})
	t.Run(flagHelp, func(t *testing.T) {
		t.Parallel()
		got := runToExit(t, launch{args: []string{commandServe, flagHelp}})
		for _, flag := range []string{flagConfig, flagTransport, flagHTTPAddr, flagReadOnly} {
			if got.code != 0 || !strings.Contains(got.stdout, flag) {
				t.Errorf("exit code %d, no %s in %q", got.code, flag, got.stdout)
			}
		}
	})
	for name, args := range map[string][]string{
		"unknown flag":      {commandServe, "--nope"},
		"unknown command":   {"nope"},
		"unknown transport": {commandServe, flagTransport, "carrier-pigeon"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rejects(t, launch{args: args})
		})
	}
}

// undeclaredOnBaseline removes what the loader of the baseline enforced or accepted without its schema saying so.
var undeclaredOnBaseline = strings.NewReplacer("/sources required\n", "/sources\n", "/sources/*/uri\n", "")

func TestGenSchema(t *testing.T) {
	t.Parallel()
	golden, err := os.ReadFile(filepath.Join("testdata", "config_fields.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := perImplementation(undeclaredOnBaseline.Replace(string(golden)), string(golden))
	dir := t.TempDir()
	for _, args := range [][]string{{commandGenSchema}, {commandGenSchema, flagOutput, schemaFile}, {commandGenSchema, flagOutputShort, schemaFile}} {
		if got := runToExit(t, launch{args: args, dir: dir}); got.code != 0 {
			t.Fatalf("%q: exit code %d: %s", args, got.code, got.stderr)
		}
		path := filepath.Join(dir, schemaFile)
		schema, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var root configSchema
		if err := json.Unmarshal(schema, &root); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(root.fields("", root), "\n") + "\n"; got != want {
			t.Errorf("%q: the schema's fields differ from testdata/config_fields.txt:\n%s", args, got)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// configSchema is read without regard to how a generator names or nests its definitions.
type configSchema struct {
	Ref                  string                  `json:"$ref"`
	Defs                 map[string]configSchema `json:"$defs"`
	Properties           map[string]configSchema `json:"properties"`
	Required             []string                `json:"required"`
	Enum                 []any                   `json:"enum"`
	Const                any                     `json:"const"`
	AnyOf                []configSchema          `json:"anyOf"`
	OneOf                []configSchema          `json:"oneOf"`
	AdditionalProperties any                     `json:"additionalProperties"`
}

func (n configSchema) fields(path string, root configSchema) []string {
	if name, isRef := strings.CutPrefix(n.Ref, "#/$defs/"); isRef {
		return root.Defs[name].fields(path, root)
	}
	var found []string
	for _, value := range n.Enum {
		if value != nil {
			found = append(found, fmt.Sprintf("%s = %v", path, value))
		}
	}
	if n.Const != nil {
		found = append(found, fmt.Sprintf("%s = %v", path, n.Const))
	}
	for _, name := range slices.Sorted(maps.Keys(n.Properties)) {
		field := path + "/" + name
		if slices.Contains(n.Required, name) {
			found = append(found, field+" required")
		} else {
			found = append(found, field)
		}
		found = append(found, n.Properties[name].fields(field, root)...)
	}
	if values, ok := n.AdditionalProperties.(object); ok {
		if ref, ok := values["$ref"].(string); ok {
			found = append(found, configSchema{Ref: ref}.fields(path+"/*", root)...)
		}
	}
	for _, option := range slices.Concat(n.AnyOf, n.OneOf) {
		found = append(found, option.fields(path, root)...)
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	database := emptyDatabase(t)
	entry := func(name, engine string, readonly, remote, pii bool) string {
		return fmt.Sprintf(`{"name":%q,"engine":%q,"readonly":%t,"remote":%t,"pii":%t}`, name, engine, readonly, remote, pii)
	}
	listing := func(entries ...string) string { return `{"sources":[` + strings.Join(entries, ",") + `]}` }
	file := writeConfig(t, sources(object{"db": object{"engine": engineSQLite, "path": "file.db", "readonly": true}, "file": sqliteSource("file.db")}))

	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"one source is named db", map[string]string{envEngine: engineSQLite, envDatabasePath: database}, nil, listing(entry("db", engineSQLite, false, false, false))},
		{
			"every slot with an engine",
			map[string]string{
				envEngine: "Postgres", envSourceName: "warehouse", envHost: "db.example.com", envPort: "5433", envReadonly: "yes",
				envSSHHost: "bastion", envSSHUser: "deploy", envDatabase: "",
				slot(3, envEngine): engineSQLite, slot(3, envDatabasePath): database, slot(12, envEngine): engineRedis, slot(12, envPII): "1", slot(2, envHost): "ignored",
			},
			nil,
			listing(entry("db12", engineRedis, false, false, true), entry("db3", engineSQLite, false, false, false), entry("warehouse", enginePostgres, true, true, false)),
		},
		{
			"DS_MCP_SOURCES, overridden by a slot",
			map[string]string{
				envSources: `{"a":{"engine":"mysql","description":"first"},"b":{"engine":"redis"}}`,
				envEngine:  engineQdrant, envSourceName: "b",
			},
			nil,
			`{"sources":[{"name":"a","engine":"mysql","description":"first","readonly":false,"remote":false,"pii":false},` + entry("b", engineQdrant, false, false, false) + `]}`,
		},
		{
			"the environment joins and overrides a file",
			map[string]string{envEngine: engineRedis},
			[]string{flagConfig, file},
			listing(entry("db", engineRedis, false, false, false), entry("file", engineSQLite, false, false, false)),
		},
		{"blank counts as unset", map[string]string{envEngine: " ", envReadOnly: ""}, []string{flagConfig, file}, listing(entry("db", engineSQLite, true, false, false), entry("file", engineSQLite, false, false, false))},
		{envReadOnly, map[string]string{envReadOnly: "on"}, []string{flagConfig, file}, listing(entry("db", engineSQLite, true, false, false), entry("file", engineSQLite, true, false, false))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := startStdio(t, serve(tc.args...).withEnv(tc.env), nil)
			if err := s.expect(toolListSources, object{}, tc.want); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, env := range map[string]map[string]string{
		"a port that is no number":         {envEngine: engineMySQL, envPort: "x"},
		"a flag that is no boolean":        {envReadOnly: "maybe"},
		"sources that are no JSON":         {envSources: "{"},
		"sources that are no object":       {envSources: "[]"},
		"an ssh host without a user":       {envEngine: engineMySQL, envSSHHost: "b"},
		"an unknown engine":                {envEngine: "duckdb"},
		"an unknown field in the sources":  {envSources: `{"a":{"engine":"mysql","hots":"x"}}`},
		"a config path that does not lead": {envConfig: "/nonexistent/config.json"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mentions []string
			for variable := range env {
				if variable == envPort || variable == envReadOnly || variable == envSSHHost {
					mentions = append(mentions, variable)
				}
			}
			rejects(t, serve().withEnv(env), mentions...)
		})
	}
	t.Run("pii lists", func(t *testing.T) {
		t.Parallel()
		s := startStdio(t, serve().withEnv(map[string]string{
			envEngine: engineSQLite, envDatabasePath: database, envPIIColumns: "secret, other_*", envPIIValues: "[]", envPIIMode: "HASH",
		}), nil)
		if err := s.expect(toolQuery, onSource("db", "SELECT 'a@b.co' AS secret, 'a@b.co' AS other_x, 'a@b.co' AS plain"),
			tabular(`["secret","other_x","plain"]`, `[["`+hashedEmail+`","`+hashedEmail+`","a@b.co"]]`, 1, false)); err != nil {
			t.Fatal(err)
		}
	})
}

// keyed is a workspace whose only source sends ${KEY} to a stub server, which shows what the variable expanded to.
type keyed struct {
	server *stub
	dir    string
}

func newKeyed(t *testing.T) keyed {
	t.Helper()
	k := keyed{server: startStub(t, answering(contentJSON, `{"ok":true}`)), dir: t.TempDir()}
	writeJSON(t, filepath.Join(k.dir, workspaceConfig), sources(object{"db": object{"engine": engineQdrant, "dsn": k.server.URL, "api_key": "${KEY}"}}))
	return k
}

func (k keyed) dotenv(t *testing.T, content string) {
	t.Helper()
	writeFile(t, filepath.Join(k.dir, ".env"), content)
}

func (k keyed) sends(s *session, want string) error {
	if err := s.expect(toolQuery, onSource("db", rest(http.MethodGet, "/", nil)), `{"ok":true}`); err != nil {
		return err
	}
	request, err := k.server.last()
	if err != nil {
		return err
	}
	if got := request.header.Get(headerAPIKey); got != want {
		return mismatchf("the variable expanded to %q, want %q", got, want)
	}
	return nil
}

func TestDotenv(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, content, want string }{
		{"plain", "OTHER=1\nKEY=value\n", "value"},
		{"export", "export KEY=value\n", "value"},
		{"comments and blank lines", "# note\n\nKEY=value # note\n", "value"},
		{"double quotes", `KEY="two words # kept"` + "\n", "two words # kept"},
		{"single quotes", `KEY='a$b\n'` + "\n", `a$b\n`},
		{"an equals sign", "KEY=a=b\n", "a=b"},
		{"windows line ends", "KEY=value\r\n", "value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newKeyed(t)
			k.dotenv(t, tc.content)
			if err := k.sends(startStdio(t, serve().in(k.dir), nil), tc.want); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("the environment beats .env", func(t *testing.T) {
		t.Parallel()
		k := newKeyed(t)
		k.dotenv(t, "KEY=file\n")
		s := startStdio(t, serve().in(k.dir).withEnv(map[string]string{"KEY": "process"}), nil)
		if err := k.sends(s, "process"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a .env in the working directory is not read", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".env"), "KEY=x\n")
		config := writeConfig(t, sources(object{"db": object{"engine": engineQdrant, "api_key": "${KEY}"}}))
		rejects(t, serve(flagConfig, config).in(dir), "KEY")
	})
	t.Run("edits", func(t *testing.T) {
		t.Parallel()
		k := newKeyed(t)
		s := startStdio(t, serve().in(k.dir), nil)
		query := onSource("db", rest(http.MethodGet, "/", nil))
		runChecks(
			t,
			s.refuses("without the variable", toolQuery, query, "KEY"),
			check{name: "an added .env is picked up", run: func() error {
				k.dotenv(t, "KEY=first\n")
				return k.sends(s, "first")
			}},
			check{name: "a changed .env is picked up", issue: issueDotenv, run: func() error {
				k.dotenv(t, "KEY=second one\n")
				return k.sends(s, "second one")
			}},
			check{name: "a removed .env is picked up", issue: issueDotenv, run: func() error {
				if err := os.Remove(filepath.Join(k.dir, ".env")); err != nil {
					return err
				}
				return s.refuse(toolQuery, query, "KEY")
			}},
		)
	})
}

func TestConfigPaths(t *testing.T) {
	t.Parallel()
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(mustDir(t, dir, "data"), "dev.db"), "")
	writeFile(t, filepath.Join(home, "home.db"), "")
	config := writeJSON(t, filepath.Join(dir, configFile), sources(object{"relative": sqliteSource("data/dev.db"), "tilde": sqliteSource("~/home.db")}))
	s := startStdio(t, serve(flagConfig, config).withEnv(map[string]string{envHome: home}), nil)
	runChecks(
		t,
		s.expects("a relative path starts at the config file", toolPing, object{"source": "relative"}, pinged),
		s.expects("a tilde is the home directory", toolPing, object{"source": "tilde"}, pinged),
	)
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	server := startStub(t, hang(requestDeadline))
	source := object{"engine": engineElasticsearch, "dsn": server.URL}
	timesOut := func(s *session) check {
		return s.refuses("a slow query times out", toolQuery, onSource("db", rest(http.MethodGet, "/", nil)), "timed out", "1")
	}
	t.Run("file", func(t *testing.T) {
		t.Parallel()
		runChecks(t, timesOut(startConfigured(t, with(sources(object{"db": source}), "query_timeout_seconds", 1))))
	})
	t.Run("environment", func(t *testing.T) {
		t.Parallel()
		runChecks(t, timesOut(startStdio(t, serve().withEnv(map[string]string{
			envEngine: engineElasticsearch, envDSN: server.URL, envQueryTimeout: "1",
		}), nil)))
	})
}
