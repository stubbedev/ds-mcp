package sql

import (
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func TestLocate(t *testing.T) {
	t.Parallel()

	find := func(r Relation) (Matches, error) {
		return map[Relation]Matches{
			{"", "one"}:    {Schemas: []string{"a"}},
			{"", "both"}:   {Schemas: []string{"a", "b"}},
			{"", "known"}:  {Schemas: []string{"b", "a"}, Resolved: true},
			{"", "a.dot"}:  {Schemas: []string{"c"}},
			{"a", "dot"}:   {Schemas: []string{"a"}},
			{"b", "both"}:  {Schemas: []string{"b"}},
			{"b", "x.y.z"}: {Schemas: []string{"b"}},
		}[r], nil
	}
	for wanted, want := range map[Relation]struct {
		found Relation
		err   string
	}{
		{"", "one"}:     {found: Relation{"a", "one"}},
		{"", "known"}:   {found: Relation{"b", "known"}},
		{"", "a.dot"}:   {found: Relation{"c", "a.dot"}},
		{"", "b.both"}:  {found: Relation{"b", "both"}},
		{"b", "x.y.z"}:  {found: Relation{"b", "x.y.z"}},
		{"", "both"}:    {err: `the table "both" exists in the schemas a, b; choose`},
		{"", "none"}:    {err: `postgres has no table "none"`},
		{"", "a.none"}:  {err: `postgres has no table "none" in the schema "a"`},
		{"a", "b.both"}: {err: `postgres has no table "b.both" in the schema "a"`},
	} {
		got, err := wanted.Locate(config.Postgres, "choose", find)
		message := ""
		if err != nil {
			message = err.Error()
		}
		if got != want.found || message != want.err {
			t.Errorf("%+v = %+v, %q, want %+v", wanted, got, message, want)
		}
	}
}
