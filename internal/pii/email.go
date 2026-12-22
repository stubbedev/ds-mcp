package pii

import (
	"strings"
	"unicode/utf8"
)

func nextEmail(s string, from int) (span, bool) {
	for i := from; ; {
		offset := strings.IndexByte(s[i:], '@')
		if offset < 0 {
			return span{}, false
		}
		at := i + offset
		i = at + 1
		start := emailStart(s, from, at)
		if start == at {
			continue
		}
		if end := emailEnd(s, i); end != noMatch {
			return span{start, end}, true
		}
	}
}

func emailStart(s string, from, at int) int {
	start := at
	for start > from {
		r, width := utf8.DecodeLastRuneInString(s[from:start])
		if !isEmailLocalRune(r) {
			break
		}
		start -= width
	}
	for start < at && !isBoundary(s, start) {
		_, width := utf8.DecodeRuneInString(s[start:])
		start += width
	}
	return start
}

func emailEnd(s string, domain int) int {
	end := noMatch
	for i := domain; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if !isEmailDomainRune(r) {
			break
		}
		if r == '.' && i > domain {
			if tldEnd := topLevelDomainEnd(s, i+width); tldEnd != noMatch {
				end = tldEnd
			}
		}
		i += width
	}
	return end
}

const minTopLevelDomainLen = 2

func topLevelDomainEnd(s string, i int) int {
	end := noMatch
	for length := 1; ; length++ {
		r, width := utf8.DecodeRuneInString(s[i:])
		if !foldsToLetter(r) {
			return end
		}
		i += width
		if length >= minTopLevelDomainLen && isBoundary(s, i) {
			end = i
		}
	}
}

func isEmailLocalRune(r rune) bool {
	return isEmailDomainRune(r) || r == '_' || r == '%' || r == '+'
}

func isEmailDomainRune(r rune) bool {
	return foldsToLetter(r) || '0' <= r && r <= '9' || r == '.' || r == '-'
}

func foldsToLetter(r rune) bool {
	const longS, kelvin = 'ſ', '\u212A'
	return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || r == longS || r == kelvin
}
