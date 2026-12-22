package sql

import "strings"

// The names drivers give their types.
const (
	TypeDate      = "DATE"
	TypeTime      = "TIME"
	TypeDateTime  = "DATETIME"
	TypeTimestamp = "TIMESTAMP"
	TypeGeometry  = "GEOMETRY"
)

const (
	utcOffset       = "+00:00"
	fractionZeros   = "00"
	fractionStep    = 3
	dateLength      = len("2006-01-02")
	monthStart      = len("2006-")
	dayStart        = len("2006-01-")
	missingDatePart = fractionZeros
)

// TrimFraction cuts the zeros off the fraction of a second in a time and pads
// what is left to 3, 6 or 9 digits.
func TrimFraction(text string) string {
	point := strings.IndexByte(text, '.')
	if point < 0 {
		return text
	}
	end := point + 1
	for end < len(text) && '0' <= text[end] && text[end] <= '9' {
		end++
	}
	digits := strings.TrimRight(text[point+1:end], "0")
	if digits == "" {
		return text[:point] + text[end:]
	}
	missing := (fractionStep - len(digits)%fractionStep) % fractionStep
	return text[:point+1] + digits + fractionZeros[:missing] + text[end:]
}

// UTCTimestamp turns "2026-01-02 03:04:05" into RFC 3339. A date that does not
// exist, such as MySQL's 0000-00-00, stays as it is.
func UTCTimestamp(text string) string {
	if len(text) <= dateLength || text[monthStart:dayStart-1] == missingDatePart || text[dayStart:dateLength] == missingDatePart {
		return text
	}
	return text[:dateLength] + "T" + TrimFraction(text[dateLength+1:]) + utcOffset
}
