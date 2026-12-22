package pii

import (
	"bytes"
	"unicode"
	"unicode/utf8"
)

type glob struct {
	literals [][]byte
}

func compileGlob(pattern string) glob {
	return glob{literals: bytes.Split(appendLower(nil, pattern), []byte{'*'})}
}

func matchAny(globs []glob, lowered []byte) bool {
	for _, g := range globs {
		if g.match(lowered) {
			return true
		}
	}
	return false
}

func (g glob) match(lowered []byte) bool {
	last := len(g.literals) - 1
	if last == 0 {
		return bytes.Equal(lowered, g.literals[0])
	}
	rest, ok := bytes.CutPrefix(lowered, g.literals[0])
	if !ok {
		return false
	}
	rest, ok = bytes.CutSuffix(rest, g.literals[last])
	if !ok {
		return false
	}
	for _, literal := range g.literals[1:last] {
		at := bytes.Index(rest, literal)
		if at < 0 {
			return false
		}
		rest = rest[at+len(literal):]
	}
	return true
}

func appendLower(dst []byte, s string) []byte {
	for _, r := range s {
		switch r {
		case 'İ':
			dst = append(dst, "i\u0307"...)
		case 'ς':
			dst = utf8.AppendRune(dst, 'σ')
		default:
			dst = utf8.AppendRune(dst, unicode.ToLower(r))
		}
	}
	return dst
}
