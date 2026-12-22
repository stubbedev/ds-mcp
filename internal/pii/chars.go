package pii

import (
	"slices"
	"unicode"
	"unicode/utf8"
)

const (
	// digitClass is also the width of a digit.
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

const (
	decimalBase = 10
	// nonASCIIDigitLead is the first byte of the first digit outside ASCII, U+0660.
	nonASCIIDigitLead = 0xD9
)

// zeros has the zero of each script, in order. Its other digits follow it.
var zeros = func() []rune {
	var zeros []rune
	for _, r := range unicode.Nd.R16 {
		for zero := rune(r.Lo); zero <= rune(r.Hi); zero += decimalBase {
			zeros = append(zeros, zero)
		}
	}
	for _, r := range unicode.Nd.R32 {
		for zero := rune(r.Lo); zero <= rune(r.Hi); zero += decimalBase {
			zeros = append(zeros, zero)
		}
	}
	return zeros
}()

func digitWidth(s string, i int) int {
	if i >= len(s) {
		return 0
	}
	if s[i] < nonASCIIDigitLead {
		return int(classes[s[i]] & digitClass)
	}
	_, width := nonASCIIDigit(s, i)
	return width
}

// digitValue has width 0 when there is no digit at i.
func digitValue(s string, i int) (value, width int) {
	if i >= len(s) {
		return 0, 0
	}
	if s[i] < nonASCIIDigitLead {
		return int(s[i] - '0'), int(classes[s[i]] & digitClass)
	}
	return nonASCIIDigit(s, i)
}

func nonASCIIDigit(s string, i int) (value, width int) {
	r, width := utf8.DecodeRuneInString(s[i:])
	at, found := slices.BinarySearch(zeros, r)
	if !found {
		at--
	}
	if value := int(r - zeros[at]); value < decimalBase {
		return value, width
	}
	return 0, 0
}

// characterValue is the value of a letter or digit as an IBAN counts them.
func characterValue(s string, i int) (value, width int) {
	if hasByte(s, i, isLetter) {
		return int(s[i]|0x20-'a') + decimalBase, 1
	}
	return digitValue(s, i)
}
