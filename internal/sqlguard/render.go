package sqlguard

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ajitpratap0/GoSQLX/pkg/sql/tokenizer"
)

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var queryOpeners = setOf(kwUnion, kwAll, kwDistinct, kwExcept, kwIntersect, kwExplain, kwDescribe, kwDesc)

type rendering struct {
	sql   string
	names map[string]string
}

func upperName(t token) string {
	if t.kind == word {
		return t.key
	}
	return strings.ToUpper(t.text)
}

func (g grammar) render(tokens []token) rendering {
	if last := len(tokens) - 1; tokens[last].isSymbol(statementEnd) {
		tokens = tokens[:last]
	}
	r := renderer{grammar: g, prefix: placeholderPrefix(tokens), names: map[string]string{}}
	for at := range tokens {
		r.write(cursor{tokens, at})
	}
	return rendering{sql: r.out.String(), names: r.names}
}

func placeholderPrefix(tokens []token) string {
	prefix := "quoted_name_"
	for _, t := range tokens {
		if strings.HasPrefix(t.text, prefix) {
			prefix = t.text + string(underscore)
		}
	}
	return prefix
}

type renderer struct {
	grammar
	out    strings.Builder
	prefix string
	names  map[string]string
}

func (r *renderer) write(c cursor) {
	t := c.current()
	if t.kind == executableComment || (t.kind == literal && r.joinsLiterals && c.previous().kind == literal) {
		return
	}
	if !t.glued && r.out.Len() > 0 {
		r.out.WriteByte(' ')
	}
	switch {
	case t.kind == literal:
		r.out.WriteByte(singleQuote)
		r.out.WriteString(strings.Map(plainLiteral, t.text))
		r.out.WriteByte(singleQuote)
	case t.kind == quotedName:
		r.writeName(t.text)
	case t.is(kwTable) && r.tableStatement && opensQuery(c):
		r.out.WriteString(kwSelect + " * " + kwFrom)
	case t.kind == word && namesColumn(c):
		r.writeName(t.text)
	default:
		r.out.WriteString(t.text)
	}
}

func (r *renderer) writeName(name string) {
	if !plainName.MatchString(name) {
		placeholder := r.prefix + strconv.Itoa(len(r.names))
		r.names[placeholder] = name
		name = placeholder
	}
	r.out.WriteByte(r.nameQuote)
	r.out.WriteString(name)
	r.out.WriteByte(r.nameQuote)
}

func opensQuery(c cursor) bool {
	return c.opensStatement() || (c.previous().kind == word && queryOpeners.has(c.previous().key))
}

func namesColumn(c cursor) bool {
	previous, next := c.previous(), c.following()
	switch {
	case c.isCall() || !tokenizer.IsKeyword(c.current().key):
		return false
	case previous.isSymbol(dot):
		return true
	case previous.isSymbol(openParen):
		return !c.current().is(kwMax) && (next.isSymbol(comma) || next.isSymbol(closeParen))
	}
	return operandStart.matches(previous) && (c.at+1 == len(c.tokens) || operandEnd.matches(next))
}

type tokenSet struct {
	keywords keywordSet
	symbols  string
}

func (s tokenSet) matches(t token) bool {
	return (t.kind == word && s.keywords.has(t.key)) || (t.kind == symbol && strings.Contains(s.symbols, t.text))
}

var (
	operandStart = tokenSet{setOf(kwSelect, kwDistinct, kwWhere, kwAnd, kwOr, kwOn, kwHaving, kwBy, kwWhen, kwThen, kwElse), comma + comparison + "+-*/%|"}
	operandEnd   = tokenSet{setOf(
		kwFrom, kwAs, kwIs, kwIn, kwLike, kwIlike, kwBetween, kwAnd, kwOr, kwAsc, kwDesc, kwLimit, kwThen, kwElse,
		kwEnd,
	), comma + closeParen + comparison + "!:"}
)

const (
	comparison     = "=<>"
	firstPrintable = ' '
	lastPrintable  = '~'
)

var quoting = []rune{singleQuote, doubleQuote, backtick, backslash}

func plainLiteral(r rune) rune {
	if r < firstPrintable || r > lastPrintable || slices.Contains(quoting, r) {
		return underscore
	}
	return r
}
