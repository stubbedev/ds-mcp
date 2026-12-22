package source

import (
	"encoding/json/jsontext"
	"testing"
)

func TestStructured(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ query, want string }{
		"document":             {`{"find":"c"}`, `{"find":"c"}`},
		"stringified document": {`" {\"find\":\"c\"} "`, `{"find":"c"}`},
		"stringified command":  {`"[\"GET\",\"k\"]"`, `["GET","k"]`},
		"text that is no JSON": {`"SELECT 1"`, `"SELECT 1"`},
		"only one level":       {`"\"[1]\""`, `"[1]"`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := Structured(jsontext.Value(tc.query)); string(got) != tc.want {
				t.Errorf("Structured(%s) = %s, want %s", tc.query, got, tc.want)
			}
		})
	}
}
