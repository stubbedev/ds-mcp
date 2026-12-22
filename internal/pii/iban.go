package pii

const (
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

func matchIBAN(s string, i int) int {
	if !hasByte(s, i+1, isLetter) {
		return noMatch
	}
	i = skipDigits(s, i+2, ibanCheckDigits)
	if i == noMatch {
		return noMatch
	}
	end := noMatch
	for groups := 0; ; groups++ {
		groupEnd, length := alphanumericGroup(s, i)
		if groups >= minIBANGroups {
			if 0 < length && length < ibanGroupLen && isBoundary(s, groupEnd) {
				end = groupEnd
			} else if isBoundary(s, i) {
				end = i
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
	for length < ibanGroupLen && hasByte(s, i+length, isAlphanumeric) {
		length++
	}
	return i + length, length
}

func validIBAN(value string) bool {
	var compact [maxIBANLen]byte
	count := 0
	for i := range len(value) {
		if !isAlphanumeric(value[i]) {
			continue
		}
		if count == maxIBANLen {
			return false
		}
		compact[count] = value[i]
		count++
	}
	if count < minIBANLen {
		return false
	}
	const headLen = 2 + ibanCheckDigits
	remainder := ibanRemainder(0, compact[headLen:count])
	return ibanRemainder(remainder, compact[:headLen]) == ibanModulusResult
}

func ibanRemainder(remainder int, characters []byte) int {
	for _, c := range characters {
		if isDigit(c) {
			remainder = (remainder*10 + int(c-'0')) % ibanModulus
		} else {
			remainder = (remainder*100 + int(c|0x20-'a') + 10) % ibanModulus
		}
	}
	return remainder
}
