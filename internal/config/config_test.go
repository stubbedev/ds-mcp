package config

import (
	"bytes"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testHome = "/home/u"

func testEnvironment(vars map[string]string) Environment {
	return Environment{
		Lookup: func(name string) (string, bool) {
			value, ok := vars[name]
			return value, ok
		},
		List: func() []string {
			var entries []string
			for name, value := range vars {
				entries = append(entries, name+"="+value)
			}
			return entries
		},
		HomeDir:   func() (string, error) { return testHome, nil },
		ConfigDir: func() (string, error) { return testHome + "/.config", nil },
	}
}

func parseWith(raw string, vars map[string]string) (*Config, error) {
	return parse([]byte(raw), variables{env: testEnvironment(vars)})
}

func minimal(engine, extra string) string {
	return `{"sources":{"s":{"engine":"` + engine + `"` + extra + `}}}`
}

func mustParse(t *testing.T, raw string) *Config {
	t.Helper()
	cfg, err := parseWith(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func newLoader(t *testing.T, env Environment, readOnly bool) (*Loader, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	loader, err := NewLoader(env, slog.New(slog.NewTextHandler(&logs, nil)), readOnly)
	if err != nil {
		t.Fatal(err)
	}
	return loader, &logs
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsInvalidConfigs(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw  string
		want []string
	}{
		"unknown root field":     {`{"sources":{},"nope":1}`, []string{"nope"}},
		"unknown source field":   {minimal("mysql", `,"nope":1`), []string{"nope", "/sources/s"}},
		"unknown ssh field":      {minimal("mysql", `,"ssh":{"host":"b","user":"u","nope":1}`), []string{"nope", "/sources/s/ssh"}},
		"unknown pii field":      {minimal("mysql", `,"pii":{"nope":1}`), []string{"nope", "/sources/s/pii"}},
		"unknown engine":         {minimal("duckdb", `,"path":"demo.duckdb"`), []string{"duckdb", "/sources/s"}},
		"missing engine":         {`{"sources":{"s":{}}}`, []string{`source "s"`, "`engine` is required"}},
		"null source":            {`{"sources":{"s":null}}`, []string{`source "s"`, "`engine` is required"}},
		"no sources":             {`{"sources":{}}`, []string{"config has no sources"}},
		"sources omitted":        {`{}`, []string{"config has no sources"}},
		"trailing data":          {minimal("mysql", "") + "x", []string{"invalid character"}},
		"path on mysql":          {minimal("mysql", `,"path":"demo.db"`), []string{`source "s"`, "sqlite-only"}},
		"sqlite without path":    {minimal("sqlite", ""), []string{`source "s"`, "sqlite needs `path`"}},
		"sqlite over ssh":        {minimal("sqlite", `,"path":"x","ssh":{"host":"b","user":"u"}`), []string{"local file"}},
		"sqlite in docker":       {minimal("sqlite", `,"path":"x","docker":{"container":"c"}`), []string{"local file"}},
		"dsn and host":           {minimal("mysql", `,"dsn":"mysql://x","host":"y"`), []string{`source "s"`, "mutually exclusive"}},
		"uri and host":           {minimal("mysql", `,"uri":"mysql://x","host":"y"`), []string{"mutually exclusive"}},
		"dsn and uri":            {minimal("mysql", `,"dsn":"mysql://x","uri":"mysql://y"`), []string{"/sources/s", "alias"}},
		"ssh and docker":         {minimal("mysql", `,"ssh":{"host":"b","user":"u"},"docker":{"container":"db"}`), []string{`source "s"`, "mutually exclusive"}},
		"ssh without host":       {minimal("mysql", `,"ssh":{"user":"u"}`), []string{"`ssh.host` is required"}},
		"ssh without user":       {minimal("mysql", `,"ssh":{"host":"b"}`), []string{"`ssh.user` is required"}},
		"docker sans container":  {minimal("mysql", `,"docker":{}`), []string{"`docker.container` is required"}},
		"default_database":       {minimal("mysql", `,"default_database":"d"`), []string{"mongodb-only"}},
		"api_key":                {minimal("mysql", `,"api_key":"k"`), []string{"elasticsearch/opensearch/qdrant only"}},
		"port out of range":      {minimal("mysql", `,"port":65536`), []string{"/sources/s/port"}},
		"unknown pii detector":   {minimal("mysql", `,"pii":{"values":["nope"]}`), []string{"/sources/s/pii", "unknown pii value detector", "email, credit_card"}},
		"unknown pii mode":       {minimal("mysql", `,"pii":{"mode":"nonsense"}`), []string{"unknown pii mode", "nonsense"}},
		"unset variable":         {minimal("mysql", `,"password":"${UNSET_VAR}"`), []string{`source "s"`, "password", "UNSET_VAR"}},
		"unset ssh variable":     {minimal("mysql", `,"ssh":{"host":"b","user":"u","passphrase":"${UNSET_VAR}"}`), []string{"ssh.passphrase", "UNSET_VAR"}},
		"unterminated reference": {minimal("mysql", `,"password":"${OPEN"`), []string{`source "s"`, "password", "unterminated ${"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseWith(tc.raw, nil)
			if err == nil {
				t.Fatal("accepted")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
		})
	}
}

func TestAcceptsValidConfigs(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"sqlite with a path":     minimal("sqlite", `,"path":"/tmp/x.db"`),
		"bare mysql":             minimal("mysql", ""),
		"bare mongodb":           minimal("mongodb", ""),
		"dsn through ssh":        minimal("postgres", `,"dsn":"postgres://x","ssh":{"host":"b","user":"u","use_agent":true}`),
		"ssh without auth":       minimal("mysql", `,"host":"h","ssh":{"host":"b","user":"u"}`),
		"api key":                minimal("qdrant", `,"api_key":"k"`),
		"null optional settings": `{"$schema":null,"http":null,"query_timeout_seconds":null,"sources":{"s":{"engine":"mysql","host":null,"pii":null,"ssh":null}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := parseWith(raw, nil); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	cfg := mustParse(t, minimal("mysql", `,"ssh":{"host":"b","user":"u"}`))
	src := cfg.Sources["s"]
	if cfg.HTTP.Addr != "127.0.0.1:7100" || cfg.HTTP.Path != "/mcp" {
		t.Errorf("HTTP = %+v", cfg.HTTP)
	}
	if src.Engine != MySQL || src.SSH.Port != 22 {
		t.Errorf("engine %q, ssh port %d", src.Engine, src.SSH.Port)
	}
	if cfg.QueryTimeout() != 30*time.Second || src.ConnectTimeout() != 10*time.Second {
		t.Errorf("timeouts %s, %s", cfg.QueryTimeout(), src.ConnectTimeout())
	}

	set := mustParse(t, `{"query_timeout_seconds":0,"http":{"addr":"x:1"},"sources":{"s":{"engine":"mysql","connect_timeout_seconds":4294967295}}}`)
	if set.HTTP.Addr != "x:1" || set.HTTP.Path != "/mcp" {
		t.Errorf("HTTP = %+v", set.HTTP)
	}
	if set.QueryTimeout() != 0 || set.Sources["s"].ConnectTimeout() != 4294967295*time.Second {
		t.Errorf("timeouts %s, %s", set.QueryTimeout(), set.Sources["s"].ConnectTimeout())
	}
}

func TestURIIsAnAliasOfDSN(t *testing.T) {
	t.Parallel()
	cfg, err := parseWith(minimal("mongodb", `,"uri":"mongodb://${H}"`), map[string]string{"H": "localhost"})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sources["s"].DSN; got != "mongodb://localhost" {
		t.Errorf("DSN = %q", got)
	}
}

func TestExpandsVariablesInSecretFields(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"A": "one", "B": "two", "EMPTY": ""}
	raw := minimal("qdrant", `,"password":"${A}-${B}${EMPTY}$","dsn":"x://${A}","api_key":"${B}","user":"${A}",`+
		`"ssh":{"host":"b","user":"u","password":"${A}","passphrase":"${B}","identity_file":"~/.ssh/id"}`)
	cfg, err := parseWith(raw, vars)
	if err != nil {
		t.Fatal(err)
	}
	src := cfg.Sources["s"]
	got := []string{src.Password, src.DSN, src.APIKey, src.User, src.SSH.Password, src.SSH.Passphrase, src.SSH.IdentityFile}
	want := []string{"one-two$", "x://one", "two", "${A}", "one", "two", testHome + "/.ssh/id"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTildeWithoutAHomeIsAnError(t *testing.T) {
	t.Parallel()
	env := testEnvironment(nil)
	noHome := errors.New("no home")
	env.HomeDir = func() (string, error) { return "", noHome }
	_, err := parse([]byte(minimal("sqlite", `,"path":"~/x.db"`)), variables{env: env})
	if !errors.Is(err, noHome) {
		t.Errorf("err = %v", err)
	}
}

func TestErrorsDoNotLeakSecrets(t *testing.T) {
	t.Parallel()
	const secret = "87654321"
	for name, tc := range map[string]struct{ config, dotenv string }{
		"unterminated":     {config: minimal("mysql", `,"password":"`+secret+`${X"`)},
		"unterminated dsn": {config: minimal("mysql", `,"dsn":"mysql://u:`+secret+`@h/${X"`)},
		"not a variable":   {config: minimal("mysql", `,"password":"a${`+secret+`}"`)},
		"unset variable":   {config: minimal("mysql", `,"password":"`+secret+`${X}"`)},
		"number password":  {config: minimal("mysql", `,"password":`+secret)},
		"number in ssh":    {config: minimal("mysql", `,"ssh":{"host":"h","user":"u","password":`+secret+`}`)},
		"both dsn and uri": {config: minimal("mysql", `,"dsn":"`+secret+`","uri":"`+secret+`"`)},
		"malformed dotenv": {config: minimal("mysql", ""), dotenv: "PASS WORD!" + secret + "\nX=" + secret + "\n"},
		"unclosed quote":   {config: minimal("mysql", ""), dotenv: `X="` + secret + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.json")
			writeFile(t, path, tc.config)
			writeFile(t, filepath.Join(filepath.Dir(path), DotenvFileName), tc.dotenv)
			loader, _ := newLoader(t, testEnvironment(nil), false)
			_, err := loader.Load(path)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks the secret: %v", err)
			}
		})
	}
}

func TestDotenvBesideTheConfig(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		dotenv  string
		process map[string]string
		want    string
		wantErr string
	}{
		"supplies variables":       {dotenv: "PW=fromdotenv\n", want: "fromdotenv"},
		"comments, quotes, export": {dotenv: "# note\n\nexport PW=\"from dotenv\"\n", want: "from dotenv"},
		"process wins":             {dotenv: "PW=fromdotenv\n", process: map[string]string{"PW": "real"}, want: "real"},
		"missing name":             {dotenv: "PW=x\n=y\n", wantErr: "malformed"},
		"no assignment":            {dotenv: "PW=x\ngarbage", wantErr: "malformed"},
		"bad name":                 {dotenv: "PW=x\nnot a pair!\n", wantErr: "malformed"},
		"does not have it":         {dotenv: "OTHER=x\n", wantErr: "PW not set"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.json")
			writeFile(t, path, minimal("mysql", `,"password":"${PW}"`))
			writeFile(t, filepath.Join(filepath.Dir(path), DotenvFileName), tc.dotenv)
			loader, _ := newLoader(t, testEnvironment(tc.process), false)
			cfg, err := loader.Load(path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), DotenvFileName) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Sources["s"].Password; got != tc.want {
				t.Errorf("password = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRelativePathsResolveAgainstTheConfigDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	writeFile(t, path, `{"sources":{
		"lite":{"engine":"sqlite","path":"data/dev.db"},
		"abs":{"engine":"sqlite","path":"/abs/dev.db"},
		"ssh":{"engine":"mysql","ssh":{"host":"b","user":"u","identity_file":"keys/id","known_hosts_file":"~/kh"}}}}`)
	loader, _ := newLoader(t, testEnvironment(nil), false)
	cfg, err := loader.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{
		cfg.Sources["lite"].Path, cfg.Sources["abs"].Path, cfg.Sources["ssh"].Path,
		cfg.Sources["ssh"].SSH.IdentityFile, cfg.Sources["ssh"].SSH.KnownHostsFile,
	}
	want := []string{filepath.Join(dir, "data/dev.db"), "/abs/dev.db", "", filepath.Join(dir, "keys/id"), testHome + "/kh"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPIIForms(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		extra string
		want  *PIIRules
	}{
		"absent":    {``, nil},
		"off":       {`,"pii":false`, nil},
		"no rules":  {`,"pii":{"columns":[],"values":[]}`, nil},
		"on":        {`,"pii":true`, &PIIRules{DefaultPIIColumns, Detectors, PIIRedact}},
		"long form": {`,"pii":{"columns":["email"],"values":["iban"],"mode":"hash"}`, &PIIRules{[]string{"email"}, []Detector{DetectIBAN}, PIIHash}},
		"mode only": {`,"pii":{"mode":"drop"}`, &PIIRules{DefaultPIIColumns, Detectors, PIIDrop}},
		"no values": {`,"pii":{"columns":["email"],"values":[]}`, &PIIRules{[]string{"email"}, nil, PIIRedact}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := mustParse(t, minimal("mysql", tc.extra)).Sources["s"].PII
			if got == nil || tc.want == nil {
				if got != tc.want {
					t.Errorf("got %+v, want %+v", got, tc.want)
				}
				return
			}
			if !slices.Equal(got.Columns, tc.want.Columns) || !slices.Equal(got.Detectors, tc.want.Detectors) || got.Mode != tc.want.Mode {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEnvironmentConfig(t *testing.T) {
	t.Parallel()
	if cfg, err := testEnvironment(map[string]string{"DS_MCP_ENGINE": " "}).config(); cfg != nil || err != nil {
		t.Fatalf("nothing set: got %v, %v", cfg, err)
	}
	cfg, err := testEnvironment(map[string]string{
		"DS_MCP_ENGINE":              "Postgres",
		"DS_MCP_SOURCE_NAME":         "warehouse",
		"DS_MCP_HOST":                "db.example.com",
		"DS_MCP_PORT":                "5433",
		"DS_MCP_READONLY":            "true",
		"DS_MCP_DATABASE":            "",
		"DS_MCP_PASSWORD":            "${PW}",
		"PW":                         "sekret",
		"DS_MCP_SSH_HOST":            "bastion",
		"DS_MCP_SSH_USER":            "deploy",
		"DS_MCP_SSH_USE_AGENT":       "yes",
		"DS_MCP_PII_COLUMNS":         "a, b,",
		"DS_MCP_PII_VALUES":          "[]",
		"DS_MCP_PII_MODE":            "HASH",
		"DS_MCP_3_ENGINE":            "sqlite",
		"DS_MCP_3_PATH":              "~/slot3.db",
		"DS_MCP_12_ENGINE":           "redis",
		"DS_MCP_12_SOURCE_NAME":      "inline",
		"DS_MCP_12_PII":              "on",
		"DS_MCP_12_DOCKER_CONTAINER": "c",
		"DS_MCP_12_DOCKER_PORT":      "6380",
		"DS_MCP_SOURCES":             `{"inline":{"engine":"mysql"},"kept":{"engine":"mysql"}}`,
	}).config()
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(cfg.Sources)); !slices.Equal(got, []string{"db3", "inline", "kept", "warehouse"}) {
		t.Fatalf("sources = %q", got)
	}
	src := cfg.Sources["warehouse"]
	if src.Engine != Postgres || src.Host != "db.example.com" || src.Port != 5433 || !src.ReadOnly || src.Database != "" || src.Password != "sekret" {
		t.Errorf("warehouse = %+v", src)
	}
	if want := (SSH{Host: "bastion", User: "deploy", Port: 22, UseAgent: true}); *src.SSH != want {
		t.Errorf("ssh = %+v", *src.SSH)
	}
	if !slices.Equal(src.PII.Columns, []string{"a", "b"}) || len(src.PII.Detectors) != 0 || src.PII.Mode != PIIHash {
		t.Errorf("pii = %+v", src.PII)
	}
	if slot := cfg.Sources["db3"]; slot.Engine != SQLite || slot.Path != testHome+"/slot3.db" {
		t.Errorf("db3 = %+v", slot)
	}
	inline := cfg.Sources["inline"]
	if inline.Engine != Redis || inline.PII == nil || *inline.Docker != (Docker{Container: "c", Port: 6380}) {
		t.Errorf("inline = %+v", inline)
	}
}

func TestEnvironmentConfigErrors(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		vars map[string]string
		want string
	}{
		"port":             {map[string]string{"DS_MCP_ENGINE": "mysql", "DS_MCP_PORT": "x"}, `DS_MCP_PORT="x" is not a number`},
		"readonly":         {map[string]string{"DS_MCP_2_ENGINE": "mysql", "DS_MCP_2_READONLY": "maybe"}, `DS_MCP_2_READONLY="maybe" is not a boolean`},
		"pii":              {map[string]string{"DS_MCP_ENGINE": "mysql", "DS_MCP_PII": "maybe"}, `DS_MCP_PII="maybe" is not a boolean`},
		"ssh without user": {map[string]string{"DS_MCP_ENGINE": "mysql", "DS_MCP_SSH_HOST": "b"}, "DS_MCP_SSH_HOST is set but DS_MCP_SSH_USER is not"},
		"sources array":    {map[string]string{"DS_MCP_SOURCES": "[]"}, "DS_MCP_SOURCES must be a JSON object"},
		"sources syntax":   {map[string]string{"DS_MCP_SOURCES": "{"}, "DS_MCP_SOURCES must be a JSON object"},
		"engine":           {map[string]string{"DS_MCP_ENGINE": "duckdb"}, "duckdb"},
		"unset variable":   {map[string]string{"DS_MCP_ENGINE": "mysql", "DS_MCP_DSN": "${NOPE}"}, `source "db": dsn: environment variable NOPE`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := testEnvironment(tc.vars).config()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestGlobalPaths(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		xdg      string
		platform string
		want     []string
	}{
		"linux":        {platform: "/home/u/.config", want: []string{"/home/u/.config/ds-mcp/config.json"}},
		"macos":        {platform: "/home/u/Library", want: []string{"/home/u/.config/ds-mcp/config.json", "/home/u/Library/ds-mcp/config.json"}},
		"xdg":          {xdg: "/xdg", platform: "/xdg", want: []string{"/xdg/ds-mcp/config.json"}},
		"relative xdg": {xdg: "xdg", platform: "/home/u/.config", want: []string{"/home/u/.config/ds-mcp/config.json"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnvironment(map[string]string{"XDG_CONFIG_HOME": tc.xdg})
			env.ConfigDir = func() (string, error) { return tc.platform, nil }
			if got := env.globalPaths(); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadGlobal(t *testing.T) {
	t.Parallel()
	const file = `{"sources":{"s":{"engine":"mysql"},"db":{"engine":"mysql"}}}`
	fromEnv := map[string]string{"DS_MCP_ENGINE": "redis", "DS_MCP_QUERY_TIMEOUT_SECONDS": "5"}
	for name, tc := range map[string]struct {
		files        map[string]string
		flag         string
		vars         map[string]string
		readOnly     bool
		want         map[string]Engine
		wantTimeout  time.Duration
		wantReadOnly bool
		wantLog      string
		wantErr      string
	}{
		"roots only":            {wantLog: "roots-only"},
		"environment only":      {vars: fromEnv, want: map[string]Engine{"db": Redis}, wantTimeout: 5 * time.Second},
		"global path":           {files: map[string]string{"xdg/ds-mcp/config.json": file}, want: map[string]Engine{"s": MySQL, "db": MySQL}, wantTimeout: 30 * time.Second},
		"platform path":         {files: map[string]string{"platform/ds-mcp/config.json": file}, want: map[string]Engine{"s": MySQL, "db": MySQL}, wantTimeout: 30 * time.Second},
		"environment overrides": {files: map[string]string{"xdg/ds-mcp/config.json": file}, vars: fromEnv, want: map[string]Engine{"s": MySQL, "db": Redis}, wantTimeout: 5 * time.Second, wantLog: "source=db"},
		"flag beats variable":   {files: map[string]string{"flag.json": minimal("mssql", "")}, flag: "flag.json", vars: map[string]string{"DS_MCP_CONFIG": "/nope"}, want: map[string]Engine{"s": MSSQL}, wantTimeout: 30 * time.Second},
		"timeout alone":         {files: map[string]string{"flag.json": minimal("mssql", "")}, flag: "flag.json", vars: map[string]string{"DS_MCP_QUERY_TIMEOUT_SECONDS": "5"}, want: map[string]Engine{"s": MSSQL}, wantTimeout: 5 * time.Second},
		"file keeps a timeout":  {files: map[string]string{"flag.json": `{"query_timeout_seconds":9,"sources":{"s":{"engine":"mssql"}}}`}, flag: "flag.json", vars: fromEnv, want: map[string]Engine{"s": MSSQL, "db": Redis}, wantTimeout: 9 * time.Second},
		"named file is missing": {flag: "missing.json", vars: fromEnv, wantErr: "missing.json"},
		"variable is missing":   {vars: map[string]string{"DS_MCP_CONFIG": "/nope/x.json"}, wantErr: "/nope/x.json"},
		"broken global file":    {files: map[string]string{"xdg/ds-mcp/config.json": `{}`}, wantErr: "no sources"},
		"read-only flag":        {files: map[string]string{"xdg/ds-mcp/config.json": file}, vars: fromEnv, readOnly: true, want: map[string]Engine{"s": MySQL, "db": Redis}, wantTimeout: 5 * time.Second, wantReadOnly: true, wantLog: "source=db"},
		"read-only variable":    {vars: map[string]string{"DS_MCP_ENGINE": "redis", "DS_MCP_READ_ONLY": "1"}, want: map[string]Engine{"db": Redis}, wantTimeout: 30 * time.Second, wantReadOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for path, content := range tc.files {
				writeFile(t, filepath.Join(dir, path), content)
			}
			vars := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg")}
			maps.Copy(vars, tc.vars)
			env := testEnvironment(vars)
			env.ConfigDir = func() (string, error) { return filepath.Join(dir, "platform"), nil }
			flag := tc.flag
			if flag != "" {
				flag = filepath.Join(dir, flag)
			}
			loader, logs := newLoader(t, env, tc.readOnly)
			cfg, err := loader.LoadGlobal(flag)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := logs.String(); (tc.wantLog == "") != (got == "") || !strings.Contains(got, tc.wantLog) {
				t.Errorf("logs = %q, want %q", got, tc.wantLog)
			}
			if tc.want == nil {
				if cfg != nil {
					t.Errorf("cfg = %+v, want none", cfg)
				}
				return
			}
			got := map[string]Engine{}
			for name, src := range cfg.Sources {
				got[name] = src.Engine
				if src.ReadOnly != tc.wantReadOnly {
					t.Errorf("source %s: read-only = %t", name, src.ReadOnly)
				}
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("sources = %v, want %v", got, tc.want)
			}
			if cfg.QueryTimeout() != tc.wantTimeout {
				t.Errorf("query timeout = %s, want %s", cfg.QueryTimeout(), tc.wantTimeout)
			}
		})
	}
}

func TestQueryTimeoutVariableMustBeANumber(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"soon", "-1", "4294967296"} {
		_, err := NewLoader(testEnvironment(map[string]string{"DS_MCP_QUERY_TIMEOUT_SECONDS": value}), slog.New(slog.DiscardHandler), false)
		if err == nil || !strings.Contains(err.Error(), "DS_MCP_QUERY_TIMEOUT_SECONDS") {
			t.Errorf("%s: err = %v", value, err)
		}
	}
}

func TestReadOnlyVariableMustBeABoolean(t *testing.T) {
	t.Parallel()
	_, err := NewLoader(testEnvironment(map[string]string{"DS_MCP_READ_ONLY": "maybe"}), slog.New(slog.DiscardHandler), true)
	if err == nil || !strings.Contains(err.Error(), "DS_MCP_READ_ONLY") {
		t.Errorf("err = %v", err)
	}
}
