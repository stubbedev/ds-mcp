package sqlguard

import (
	"maps"
	"reflect"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/config"
)

func ignoringBackslashes(l lexicon) lexicon {
	l.delimiters = maps.Clone(l.delimiters)
	for char, d := range l.delimiters {
		d.backslash = false
		l.delimiters[char] = d
	}
	return l
}

// Inspect relies on this when it does not read SQL without a backslash again.
func TestAlternatesDifferOnlyInBackslashes(t *testing.T) {
	t.Parallel()
	for engine, g := range grammars {
		for i, alternate := range g.alternates {
			if !reflect.DeepEqual(ignoringBackslashes(alternate), ignoringBackslashes(g.lexicon)) {
				t.Errorf("alternate %d of %s differs in more than backslashes", i, engine)
			}
		}
	}
}

func TestDelimitedText(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{
		`''`:         ``,
		`'plain'`:    `plain`,
		`'it''s'`:    `it's`,
		`''''`:       `'`,
		`'a\'b\\c'`:  `a'b\c`,
		`'\'' `:      `'`,
		`'é\n''ø'`:   `én'ø`,
		"`a``b`":     "a`b",
		`"two""too"`: `two"too`,
	} {
		tokens, err := grammars[config.MySQL].lexicon.scan(sql)
		if err != nil || len(tokens) != 1 || tokens[0].text != want {
			t.Errorf("%s: got %+v, %v, want the text %q", sql, tokens, err, want)
		}
	}
	for _, sql := range []string{`'`, `'a\'`, `'a''`, `'a\`} {
		if _, err := grammars[config.MySQL].lexicon.scan(sql); err == nil {
			t.Errorf("%s: no error", sql)
		}
	}
}
