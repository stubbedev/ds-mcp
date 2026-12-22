package sqlguard

import (
	"errors"
	"slices"
	"strings"
)

// answeringVerbs open the statements of MySQL that return rows, besides reads.
var answeringVerbs = setOf(kwCall, kwExecute, kwAnalyze, kwCheck, kwChecksum, kwOptimize, kwRepair, kwHandler)

var errClientCopy = errors.New("COPY ... FROM STDIN and TO STDOUT move data over the client connection, which a tool call cannot do; " +
	"write with INSERT and read with query")

// Runnable fails for a COPY that would wait for data nobody sends, or send
// data nobody reads.
func (r Report) Runnable() error {
	if !r.clientCopy || len(r.tokens) == 0 || !r.tokens[0].is(kwCopy) {
		return nil
	}
	depth := 0
	for at, t := range r.tokens {
		next := cursor{r.tokens, at}.following()
		switch {
		case t.isSymbol(openParen):
			depth++
		case t.isSymbol(closeParen):
			depth--
		case depth == 0 && (t.is(kwFrom) && next.is(kwStdin) || t.is(kwTo) && next.is(kwStdout)):
			return errClientCopy
		}
	}
	return nil
}

// ReturnsRows reports whether a statement may answer with rows. Only MySQL and
// MariaDB have to know before they run it.
func (r Report) ReturnsRows() bool {
	for _, t := range r.tokens {
		if t.kind == word {
			if r.openings.has(t.key) || answeringVerbs.has(t.key) {
				return true
			}
			break
		}
	}
	return slices.ContainsFunc(r.tokens, func(t token) bool { return t.is(kwReturning) })
}

// PossibleTables is Tables for a statement that is not a read. The parser does
// not know every write, and a table it misses would escape the PII rules, so
// each name in the statement counts.
func (r Report) PossibleTables() []string {
	if r.readOnly {
		return r.tables
	}
	names := make([]string, 0, len(r.tokens))
	for _, t := range r.tokens {
		if t.kind == word || t.kind == quotedName {
			names = append(names, t.text)
		}
	}
	if r.unscanned {
		names = slices.AppendSeq(names, strings.FieldsFuncSeq(r.sql, func(char rune) bool { return !isWordRune(char) }))
	}
	slices.Sort(names)
	return slices.Compact(names)
}
