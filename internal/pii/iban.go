package pii

const (
	ibanCountryLen    = 2
	ibanCheckDigits   = 2
	ibanGroupLen      = 4
	minIBANGroups     = 2
	maxIBANGroups     = 7
	minIBANLen        = 15
	maxIBANLen        = 34
	ibanModulus       = 97
	ibanModulusResult = 1
)

func nextIBAN(s string, from int) (span, bool) {
	for i := from; i < len(s); i++ {
		if !isLetter(s[i]) || i > 0 && isWordByte(s[i-1]) {
			continue
		}
		if end := matchIBAN(s, i); end != noMatch {
			return span{i, end}, true
		}
	}
	return span{}, false
}

// matchIBAN returns the end of the longest valid number, because the words after
// one can look like more of its groups.
func matchIBAN(s string, start int) int {
	if !hasByte(s, start+1, isLetter) {
		return noMatch
	}
	i := skipDigits(s, start+ibanCountryLen, ibanCheckDigits)
	if i == noMatch {
		return noMatch
	}
	end := noMatch
	for groups := 0; ; groups++ {
		groupEnd, length := alphanumericGroup(s, i)
		if groups >= minIBANGroups {
			if isBoundary(s, i) && validIBAN(s[start:i]) {
				end = i
			}
			if 0 < length && length < ibanGroupLen && isBoundary(s, groupEnd) && validIBAN(s[start:groupEnd]) {
				end = groupEnd
			}
		}
		if groups == maxIBANGroups || length < ibanGroupLen {
			return end
		}
		i = groupEnd
	}
}

func alphanumericGroup(s string, i int) (end, length int) {
	if i < len(s) && s[i] == ' ' {
		i++
	}
	for length < ibanGroupLen {
		width := 1
		if !hasByte(s, i, isAlphanumeric) {
			width = digitWidth(s, i)
		}
		if width == 0 {
			break
		}
		i += width
		length++
	}
	return i, length
}

func validIBAN(value string) bool {
	var compact [maxIBANLen]int
	count := 0
	for i := 0; i < len(value); {
		character, width := characterValue(value, i)
		if width == 0 {
			i++
			continue
		}
		if count == maxIBANLen {
			return false
		}
		compact[count] = character
		count++
		i += width
	}
	if count < minIBANLen {
		return false
	}
	const headLen = ibanCountryLen + ibanCheckDigits
	remainder := ibanRemainder(0, compact[headLen:count])
	return ibanRemainder(remainder, compact[:headLen]) == ibanModulusResult
}

func ibanRemainder(remainder int, characters []int) int {
	for _, character := range characters {
		scale := decimalBase
		if character >= decimalBase {
			scale *= decimalBase
		}
		remainder = (remainder*scale + character) % ibanModulus
	}
	return remainder
}
