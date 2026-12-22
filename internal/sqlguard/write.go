package sqlguard

import "errors"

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
