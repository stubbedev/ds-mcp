package sql

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

type tableRecorder struct{ tables []string }

func (r *tableRecorder) Column(tables []string, _ string) result.Action {
	r.tables = tables
	return result.Keep
}
func (*tableRecorder) Text(s string) (string, bool) { return s, false }
func (*tableRecorder) Mask([]byte) string           { return "" }

func TestParse(t *testing.T) {
	t.Parallel()

	const needsText = "postgres is a SQL source; `query` must be a SQL statement string"
	tests := map[string]struct{ query, read, any string }{
		"read":     {`"SELECT * FROM people"`, "", ""},
		"write":    {`"DELETE FROM people"`, "use execute on a writable source", ""},
		"document": {`{"find":"people"}`, needsText, needsText},
		"nothing":  {``, needsText, needsText},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for parse, want := range map[*func(config.Engine, jsontext.Value, *result.Encoder) (string, error)]string{
				new(ParseRead): tc.read, new(Parse): tc.any,
			} {
				seen := new(tableRecorder)
				out := result.New(seen)
				_, err := (*parse)(config.Postgres, jsontext.Value(tc.query), out)
				if want != "" {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("error %v, want %q", err, want)
					}
					continue
				}
				if err != nil {
					t.Error(err)
				}
				out.Sensitive("email")
				if !slices.Equal(seen.tables, []string{"people"}) {
					t.Errorf("tables %q", seen.tables)
				}
			}
		})
	}
}
