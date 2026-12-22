package pii

import (
	"unicode"
	"unicode/utf8"
)

const (
	digitClass uint8 = 1 << iota
	letterClass
	underscoreClass
	nonASCIIClass

	alphanumericClass = digitClass | letterClass
	wordClass         = alphanumericClass | underscoreClass
)

var classes = func() (table [1 << 8]uint8) {
	for i := range table {
		switch c := byte(i); {
		case c-'0' < 10:
			table[i] = digitClass
		case 'a' <= c|0x20 && c|0x20 <= 'z':
			table[i] = letterClass
		case c == '_':
			table[i] = underscoreClass
		case c >= utf8.RuneSelf:
			table[i] = nonASCIIClass
		}
	}
	return table
}()

func isDigit(c byte) bool { return classes[c]&digitClass != 0 }

func isUpper(c byte) bool { return 'A' <= c && c <= 'Z' }

func isLetter(c byte) bool { return classes[c]&letterClass != 0 }

func isAlphanumeric(c byte) bool { return classes[c]&alphanumericClass != 0 }

func isWordByte(c byte) bool { return classes[c]&wordClass != 0 }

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
