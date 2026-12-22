package sql

import (
	"strconv"
	"strings"
)

const (
	decimalBase   = 10
	wordBits      = 64
	exponentMarks = "eE"
)

// FitsNumber tells whether a JSON number literal keeps its value as a 64-bit
// integer or a float64.
func FitsNumber(literal string) bool {
	if !strings.ContainsAny(literal, "."+exponentMarks) {
		if _, err := strconv.ParseInt(literal, decimalBase, wordBits); err == nil {
			return true
		}
		if _, err := strconv.ParseUint(literal, decimalBase, wordBits); err == nil {
			return true
		}
	}
	value, err := strconv.ParseFloat(literal, wordBits)
	if err != nil {
		return false
	}
	return significantDigits(strconv.FormatFloat(value, 'e', -1, wordBits)) == significantDigits(literal)
}

func significantDigits(literal string) string {
	if exponent := strings.IndexAny(literal, exponentMarks); exponent >= 0 {
		literal = literal[:exponent]
	}
	digits := strings.Replace(strings.TrimPrefix(literal, "-"), ".", "", 1)
	return strings.Trim(digits, "0")
}
