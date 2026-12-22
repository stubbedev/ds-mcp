package redis

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"testing"
)

func TestParseCommand(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		query string
		want  command
		err   string
	}{
		"words":                {query: `["GET","k"]`, want: command{"GET", "k"}},
		"stringified":          {query: `"[\"GET\", \"key\"]"`, want: command{"GET", "key"}},
		"numbers keep literal": {query: `["SET","k",1.50,1e3,12345678901234567890]`, want: command{"SET", "k", "1.50", "1e3", "12345678901234567890"}},
		"booleans":             {query: `["SET","k",true,false]`, want: command{"SET", "k", "true", "false"}},
		"object":               {query: `{"GET":"k"}`, err: "redis sources take a command array"},
		"plain text":           {query: `"GET k"`, err: "redis sources take a command array"},
		"null":                 {query: `null`, err: "redis sources take a command array"},
		"missing":              {query: ``, err: "redis sources take a command array"},
		"empty":                {query: `[]`, err: "command is empty"},
		"nested array":         {query: `["GET",["k"]]`, err: "redis command arguments must be strings or numbers"},
		"null argument":        {query: `["GET",null]`, err: "redis command arguments must be strings or numbers"},
		"unfinished":           {query: `["GET"`, err: "parse redis command"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := parseCommand(jsontext.Value(tc.query))
			if !failsWith(err, tc.err) {
				t.Fatalf("parseCommand(%s) error = %v, want %q", tc.query, err, tc.err)
			}
			if err == nil && !slices.Equal(got, tc.want) {
				t.Errorf("parseCommand(%s) = %q, want %q", tc.query, got, tc.want)
			}
		})
	}
}

func failsWith(err error, want string) bool {
	if want == "" {
		return err == nil
	}
	return err != nil && strings.Contains(err.Error(), want)
}

func TestCheckRead(t *testing.T) {
	t.Parallel()

	reads := []string{
		"GET", "get", "Scan", "HGETALL", "INFO", "SORT_RO", "EVAL_RO", "GEOHASH", "ZDIFF", "EXPIRETIME",
		"CONFIG GET maxmemory", "config get *", "MEMORY USAGE k", "XREAD BLOCK 0 STREAMS s $",
	}
	writes := []string{
		"SET", "DEL", "FLUSHALL", "HSET", "EXPIRE", "EVAL", "SUBSCRIBE", "SORT", "PFCOUNT", "GETDEL", "BITFIELD",
		"CONFIG SET requirepass x", "CONFIG REWRITE", "CONFIG RESETSTAT", "CONFIG", "MEMORY PURGE", "MEMORY",
		"GEOSEARCHSTORE", "SINTERSTORE", "SHUTDOWN", "HGETDEL", "HGETEX", "", "nosuch",
	}
	for want, commands := range map[bool][]string{true: reads, false: writes} {
		for _, line := range commands {
			if got := command(strings.Split(line, " ")).checkRead() == nil; got != want {
				t.Errorf("checkRead(%q) allows: %t, want %t", line, got, want)
			}
		}
	}
}

func TestCheckStateless(t *testing.T) {
	t.Parallel()

	refused := map[string]string{
		"SELECT 3": "`database` argument", "select 3": "`database` argument",
		"MULTI": "MULTI", "EXEC": "EXEC", "DISCARD": "DISCARD", "watch k": "WATCH", "UNWATCH": "UNWATCH",
		"SUBSCRIBE c": "SUBSCRIBE", "PSUBSCRIBE c": "PSUBSCRIBE", "SSUBSCRIBE c": "SSUBSCRIBE",
		"UNSUBSCRIBE": "UNSUBSCRIBE", "PUNSUBSCRIBE": "PUNSUBSCRIBE", "SUNSUBSCRIBE": "SUNSUBSCRIBE",
		"MONITOR": "MONITOR", "RESET": "RESET", "QUIT": "QUIT", "HELLO 2": "HELLO", "AUTH x": "AUTH",
		"READONLY": "READONLY", "READWRITE": "READWRITE", "ASKING": "ASKING", "SYNC": "SYNC", "PSYNC ? -1": "PSYNC",
		"CLIENT REPLY OFF": "CLIENT REPLY", "client tracking on": "CLIENT TRACKING", "CLIENT NO-EVICT on": "CLIENT NO-EVICT",
		"CLIENT SETNAME x": "CLIENT SETNAME", "SCRIPT DEBUG YES": "SCRIPT DEBUG",
	}
	for line, want := range refused {
		if err := command(strings.Split(line, " ")).checkStateless(); !failsWith(err, want) {
			t.Errorf("checkStateless(%q) = %v, want an error about %q", line, err, want)
		}
	}
	for _, line := range []string{"GET SELECT", "SET k MULTI", "CLIENT", "CLIENT LIST", "CLIENT KILL ID 3", "SCRIPT LOAD x", "BLPOP k 0"} {
		if err := command(strings.Split(line, " ")).checkStateless(); err != nil {
			t.Errorf("checkStateless(%q) = %v, want no error", line, err)
		}
	}
}
