package pii

import (
	"strings"
)

const (
	jwtHeader        = "eyJ"
	minJWTSegmentLen = 4
)

func nextJWT(s string, from int) (span, bool) {
	for i := from; ; {
		offset := strings.Index(s[i:], jwtHeader)
		if offset < 0 {
			return span{}, false
		}
		start := i + offset
		i = start + len(jwtHeader)
		if !isBoundary(s, start) {
			continue
		}
		header := skipBytes(s, i, isBase64URL)
		if header-i >= minJWTSegmentLen {
			if payload := jwtSegmentEnd(s, header); payload != noMatch {
				if signature := jwtSegmentEnd(s, payload); signature != noMatch {
					return span{start, signature}, true
				}
			}
		}
		i = header
	}
}

func jwtSegmentEnd(s string, dot int) int {
	if dot >= len(s) || s[dot] != '.' {
		return noMatch
	}
	start := dot + 1
	end := skipBytes(s, start, isBase64URL)
	if end-start < minJWTSegmentLen {
		return noMatch
	}
	return end
}

func isBase64URL(c byte) bool { return isWordByte(c) || c == '-' }

const (
	pemBegin      = "-----BEGIN "
	pemPrivateKey = "PRIVATE KEY"
	pemEnd        = "-----END "
	pemDashes     = "-----"
)

func nextPrivateKey(s string, from int) (span, bool) {
	for i := from; ; {
		offset := strings.Index(s[i:], pemBegin)
		if offset < 0 {
			return span{}, false
		}
		start := i + offset
		i = start + len(pemBegin)
		if labelEnd := privateKeyLabelEnd(s, i); labelEnd != noMatch {
			return span{start, privateKeyEnd(s, labelEnd)}, true
		}
	}
}

// privateKeyEnd is the end of the text for a key that was cut off.
func privateKeyEnd(s string, i int) int {
	for {
		offset := strings.Index(s[i:], pemEnd)
		if offset < 0 {
			return len(s)
		}
		i += offset + len(pemEnd)
		if labelEnd := privateKeyLabelEnd(s, i); labelEnd != noMatch {
			return labelEnd
		}
	}
}

// privateKeyLabelEnd is the end of the line whose label starts at i.
func privateKeyLabelEnd(s string, i int) int {
	labelEnd := skipBytes(s, i, isPEMLabel)
	algorithm, found := strings.CutSuffix(s[i:labelEnd], pemPrivateKey)
	named := len(algorithm) > 1 && strings.HasSuffix(algorithm, " ")
	if found && (algorithm == "" || named) && strings.HasPrefix(s[labelEnd:], pemDashes) {
		return labelEnd + len(pemDashes)
	}
	return noMatch
}

func isPEMLabel(c byte) bool { return isUpper(c) || isDigit(c) || c == ' ' }

const (
	awsKeyInitial = 'A'
	awsPrefixLen  = 4
	awsKeyLen     = 20
)

func nextAWSKey(s string, from int) (span, bool) {
	for i := from; i+awsKeyLen <= len(s); i++ {
		offset := strings.IndexByte(s[i:], awsKeyInitial)
		if offset < 0 {
			break
		}
		i += offset
		end := i + awsKeyLen
		if end <= len(s) && isAWSPrefix(s[i:i+awsPrefixLen]) &&
			skipBytes(s[:end], i, isAWSKeyByte) == end && isBoundary(s, i) && isBoundary(s, end) {
			return span{i, end}, true
		}
	}
	return span{}, false
}

func isAWSPrefix(prefix string) bool {
	switch prefix {
	case "AKIA", "ASIA", "AIDA", "AROA":
		return true
	}
	return false
}

func isAWSKeyByte(c byte) bool { return isUpper(c) || isDigit(c) }
