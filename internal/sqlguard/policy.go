package sqlguard

import (
	"errors"
	"fmt"
	"strings"
)

var (
	errEmpty          = errors.New("the query is empty")
	errManyStatements = errors.New("more than one statement")
)

var writeVerbs = setOf(kwInsert, kwUpdate, kwDelete, kwMerge, kwReplace, kwTruncate, kwCreate, kwAlter, kwDrop)

var operandVerbs = setOf(kwUpdate, kwDelete)

type cursor struct {
	tokens []token
	at     int
}

func (c cursor) current() token { return c.tokens[c.at] }

func (c cursor) previous() token {
	if c.at == 0 {
		return token{}
	}
	return c.tokens[c.at-1]
}

func (c cursor) following() token {
	if c.at+1 == len(c.tokens) {
		return token{}
	}
	return c.tokens[c.at+1]
}

func (c cursor) opensStatement() bool {
	previous := c.previous()
	return c.at == 0 || previous.isSymbol(openParen) || previous.isSymbol(closeParen) || previous.isSymbol(statementEnd)
}

func (c cursor) isCall() bool { return c.following().isSymbol(openParen) }

func (g grammar) refuseTokens(tokens []token) error {
	if len(tokens) == 0 {
		return errEmpty
	}
	if err := g.refuseOpening(tokens); err != nil {
		return err
	}
	for at := range tokens {
		if err := g.refuseToken(cursor{tokens, at}); err != nil {
			return err
		}
	}
	return nil
}

func (g grammar) refuseOpening(tokens []token) error {
	for _, t := range tokens {
		if t.isSymbol(openParen) || t.kind == executableComment {
			continue
		}
		if t.kind == word && g.openings.has(t.key) {
			return nil
		}
		return fmt.Errorf("a read does not start with %q", t.text)
	}
	return errEmpty
}

func (g grammar) refuseToken(c cursor) error {
	t := c.current()
	switch {
	case t.kind == executableComment:
		return errors.New("the server runs the contents of /*! and /*M! comments")
	case t.isSymbol(statementEnd) && c.at+1 < len(c.tokens):
		return errManyStatements
	case t.kind != word && t.kind != quotedName:
		return nil
	}
	if c.isCall() && g.escapingCalls.has(upperName(t)) {
		return fmt.Errorf("%s gets around the read-only check", t.text)
	}
	if t.kind == quotedName {
		return nil
	}
	if g.refusedWords != nil {
		return g.refuseReserved(c)
	}
	return refuseVerb(c)
}

func (g grammar) refuseReserved(c cursor) error {
	t, next := c.current(), c.following()
	joinHint := t.is(kwMerge) && (next.is(kwJoin) || next.is(kwUnion))
	queryHint := t.is(kwUse) && (next.is(kwHint) || next.is(kwPlan))
	if !g.refusedWords.has(t.key) || joinHint || queryHint {
		return nil
	}
	return fmt.Errorf("%s is a reserved word that no read uses unquoted", t.key)
}

func refuseVerb(c cursor) error {
	t := c.current()
	if c.previous().isSymbol(dot) {
		return nil
	}
	if t.is(kwInto) {
		return errors.New("INTO writes the result somewhere")
	}
	if t.is(kwParallel) && c.following().is(kwWith) {
		return errManyStatements
	}
	if writeVerbs.has(t.key) && c.opensStatement() && (operandVerbs.has(t.key) || !c.isCall()) {
		return fmt.Errorf("%s in statement position", t.key)
	}
	return nil
}

// refuseAlternates has nothing to do without a backslash: the alternates differ in nothing else.
func (g grammar) refuseAlternates(sql string) error {
	if strings.IndexByte(sql, backslash) < 0 {
		return nil
	}
	for _, alternate := range g.alternates {
		tokens, err := alternate.scan(sql)
		if errors.Is(err, errUnterminated) && !hasStatementEnd(tokens) {
			continue
		}
		if err == nil {
			err = g.refuseTokens(tokens)
		}
		if err != nil {
			return fmt.Errorf("a server with other string escaping settings reads this differently (write a quote inside a string as ''): %w", err)
		}
	}
	return nil
}

func hasStatementEnd(tokens []token) bool {
	for _, t := range tokens {
		if t.isSymbol(statementEnd) {
			return true
		}
	}
	return false
}
