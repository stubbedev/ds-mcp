package pii

import (
	"unicode"
	"unicode/utf8"
)

func isDigit(c byte) bool { return c-'0' < 10 }

func isUpper(c byte) bool { return 'A' <= c && c <= 'Z' }

func isLetter(c byte) bool { return 'a' <= c|0x20 && c|0x20 <= 'z' }

func isAlphanumeric(c byte) bool { return isLetter(c) || isDigit(c) }

func isWordByte(c byte) bool { return isAlphanumeric(c) || c == '_' }

func isWordRune(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.Nl, unicode.Nd, unicode.Pc,
		unicode.Other_Alphabetic, unicode.Join_Control)
}

// A position is a boundary under ASCII or Unicode rules: ASCII alone misses
// values that start at punctuation after é, Unicode alone misses values
// directly after é.
func isBoundary(s string, i int) bool {
	var before, after byte
	if i > 0 {
		before = s[i-1]
	}
	if i < len(s) {
		after = s[i]
	}
	if isWordByte(before) != isWordByte(after) {
		return true
	}
	if before < utf8.RuneSelf && after < utf8.RuneSelf {
		return false
	}
	left, _ := utf8.DecodeLastRuneInString(s[:i])
	right, _ := utf8.DecodeRuneInString(s[i:])
	return isWordRune(left) != isWordRune(right)
}

func hasByte(s string, i int, class func(byte) bool) bool {
	return i < len(s) && class(s[i])
}

func skipBytes(s string, i int, class func(byte) bool) int {
	for i < len(s) && class(s[i]) {
		i++
	}
	return i
}

func digitWidth(s string, i int) int {
	if i >= len(s) {
		return 0
	}
	if s[i] < utf8.RuneSelf {
		if isDigit(s[i]) {
			return 1
		}
		return 0
	}
	r, width := utf8.DecodeRuneInString(s[i:])
	if unicode.Is(unicode.Nd, r) {
		return width
	}
	return 0
}
