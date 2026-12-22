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

func longestDigits(s string, i, atLeast, atMost int) int {
	end := noMatch
	for count := 1; count <= atMost; count++ {
		width := digitWidth(s, i)
		if width == 0 {
			break
		}
		i += width
		if count >= atLeast && isBoundary(s, i) {
			end = i
		}
	}
	return end
}

func isGroupSeparator(c byte) bool { return c == ' ' || c == '-' }

func groupedDigits(s string, i int, leading []int, atLeast, atMost int) int {
	for _, size := range leading {
		i = skipDigits(s, i, size)
		if i == noMatch || !hasByte(s, i, isGroupSeparator) {
			return noMatch
		}
		i++
	}
	return longestDigits(s, i, atLeast, atMost)
}

func nextNumber(s string, from int, match func(s string, i int) int) (span, bool) {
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
		if end := match(s, i); end != noMatch {
			return span{i, end}, true
		}
	}
	return span{}, false
}

const (
	minCardDigits = 13
	maxCardDigits = 19
	maxCardTail   = 4
	amexTail      = 5
	maxDigit      = 9
)

var (
	cardGroups = []int{4, 4, 4}
	amexGroups = []int{4, 6}
)

func nextCard(s string, from int) (span, bool) { return nextNumber(s, from, matchCard) }

func matchCard(s string, i int) int {
	if end := longestDigits(s, i, minCardDigits, maxCardDigits); end != noMatch {
		return end
	}
	if end := groupedDigits(s, i, cardGroups, 1, maxCardTail); end != noMatch {
		return end
	}
	return groupedDigits(s, i, amexGroups, amexTail, amexTail)
}

func validCard(value string) bool {
	count, sum := 0, 0
	for i := len(value) - 1; i >= 0; i-- {
		if !isDigit(value[i]) {
			continue
		}
		digit := int(value[i] - '0')
		if count%2 == 1 {
			digit *= 2
			if digit > maxDigit {
				digit -= maxDigit
			}
		}
		sum += digit
		count++
	}
	return minCardDigits <= count && count <= maxCardDigits && sum%10 == 0
}

const (
	ssnDigits       = 9
	ssnGroupScale   = 10_000
	ssnSerialDigits = 4
	ssnAreaScale    = 100 * ssnGroupScale
)

var ssnGroups = []int{3, 2}

func nextSSN(s string, from int) (span, bool) { return nextNumber(s, from, matchSSN) }

func matchSSN(s string, i int) int {
	return groupedDigits(s, i, ssnGroups, ssnSerialDigits, ssnSerialDigits)
}

func validSSN(value string) bool {
	count, number := 0, 0
	for i := range len(value) {
		if isDigit(value[i]) {
			number = number*10 + int(value[i]-'0')
			count++
		}
	}
	area, group, serial := number/ssnAreaScale, number%ssnAreaScale/ssnGroupScale, number%ssnGroupScale
	return count == ssnDigits && area != 0 && area != 666 && area < 900 && group != 0 && serial != 0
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
		if end := matchPhone(s, i+1); end != noMatch {
			return span{i, end}, true
		}
	}
	return span{}, false
}

func matchPhone(s string, i int) int {
	i = skipDigits(s, i, 1)
	if i == noMatch {
		return noMatch
	}
	end := noMatch
	for interior := range maxPhoneInterior + 1 {
		if width := digitWidth(s, i); width > 0 {
			i += width
			if interior >= minPhoneInterior {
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
	return minPhoneDigits <= digits && digits <= maxPhoneDigits && value[1] != '0'
}
