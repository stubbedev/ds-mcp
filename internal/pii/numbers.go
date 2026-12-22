package pii

import "strings"

func skipDigits(s string, i, count int) int {
	for range count {
		width := digitWidth(s, i)
		if width == 0 {
			return noMatch
		}
		i += width
	}
	return i
}

func isGroupSeparator(c byte) bool { return c == ' ' || c == '-' }

// number is a kind of number that is written in one of several shapes.
type number struct {
	shapes []shape
	valid  func(value string) bool
}

// shape is groups of digits, the last of which varies in length.
type shape struct {
	leading         []int
	atLeast, atMost int
}

func (n number) next(s string, from int) (span, bool) {
	for i := from; i < len(s); i++ {
		switch classes[s[i]] {
		case digitClass:
			if i > 0 && isWordByte(s[i-1]) {
				continue
			}
		case nonASCIIClass:
			if digitWidth(s, i) == 0 || !isBoundary(s, i) {
				continue
			}
		default:
			continue
		}
		for _, shape := range n.shapes {
			if end := shape.longest(s, i, n.valid); end != noMatch {
				return span{i, end}, true
			}
		}
	}
	return span{}, false
}

func (p shape) longest(s string, start int, valid func(value string) bool) int {
	i := start
	for _, size := range p.leading {
		i = skipDigits(s, i, size)
		if i == noMatch || !hasByte(s, i, isGroupSeparator) {
			return noMatch
		}
		i++
	}
	end := noMatch
	for count := 1; count <= p.atMost; count++ {
		width := digitWidth(s, i)
		if width == 0 {
			break
		}
		i += width
		if count >= p.atLeast && isBoundary(s, i) && valid(s[start:i]) {
			end = i
		}
	}
	return end
}

const (
	minCardDigits = 13
	maxCardDigits = 19
	maxCardTail   = 4
	amexTail      = 5
	maxDigit      = 9
)

var cards = number{
	shapes: []shape{
		{atLeast: minCardDigits, atMost: maxCardDigits},
		{leading: []int{4, 4, 4}, atLeast: 1, atMost: maxCardTail},
		{leading: []int{4, 6}, atLeast: amexTail, atMost: amexTail},
	},
	valid: validCard,
}

// validCard keeps the sums for an even and an odd number of digits to the
// right, as it reads from the left.
func validCard(value string) bool {
	count, plain, doubled := 0, 0, 0
	for i := 0; i < len(value); {
		digit, width := digitValue(value, i)
		if width == 0 {
			i++
			continue
		}
		i += width
		twice := 2 * digit
		if twice > maxDigit {
			twice -= maxDigit
		}
		plain, doubled = doubled+digit, plain+twice
		count++
	}
	return minCardDigits <= count && count <= maxCardDigits && plain%10 == 0
}

const (
	ssnDigits       = 9
	ssnGroupScale   = 10_000
	ssnSerialDigits = 4
	ssnAreaScale    = 100 * ssnGroupScale
)

var ssns = number{
	shapes: []shape{{leading: []int{3, 2}, atLeast: ssnSerialDigits, atMost: ssnSerialDigits}},
	valid:  validSSN,
}

func validSSN(value string) bool {
	number := 0
	for i := 0; i < len(value); {
		digit, width := digitValue(value, i)
		if width == 0 {
			i++
			continue
		}
		number = number*decimalBase + digit
		i += width
	}
	area, group, serial := number/ssnAreaScale, number%ssnAreaScale/ssnGroupScale, number%ssnGroupScale
	return area != 0 && area != 666 && area < 900 && group != 0 && serial != 0
}

const (
	minPhoneDigits   = 8
	maxPhoneDigits   = 15
	minPhoneInterior = 7
	maxPhoneInterior = 17
)

func nextPhone(s string, from int) (span, bool) {
	for i := from; i < len(s); i++ {
		at := strings.IndexByte(s[i:], '+')
		if at < 0 {
			break
		}
		i += at
		if end := matchPhone(s, i); end != noMatch {
			return span{i, end}, true
		}
	}
	return span{}, false
}

func matchPhone(s string, start int) int {
	i := skipDigits(s, start+len("+"), 1)
	if i == noMatch {
		return noMatch
	}
	end := noMatch
	for interior := range maxPhoneInterior + 1 {
		if width := digitWidth(s, i); width > 0 {
			i += width
			complete := digitWidth(s, i) == 0 || interior == maxPhoneInterior
			if interior >= minPhoneInterior && complete && validPhone(s[start:i]) {
				end = i
			}
			continue
		}
		if !hasByte(s, i, isPhonePunctuation) {
			break
		}
		i++
	}
	return end
}

func isPhonePunctuation(c byte) bool {
	return c == ' ' || c == '-' || c == '(' || c == ')' || c == '.'
}

func validPhone(value string) bool {
	digits := countDigits(value, maxPhoneDigits+1)
	country, _ := digitValue(value, len("+"))
	return minPhoneDigits <= digits && digits <= maxPhoneDigits && country != 0
}
