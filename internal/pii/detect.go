package pii

import (
	"cmp"
	"slices"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const noMatch = -1

type span struct {
	start, end int
}

type detector struct {
	kind      config.Detector
	minDigits int
	next      func(s string, from int) (span, bool)
	valid     func(value string) bool
}

var detectors = []detector{
	{kind: config.DetectEmail, next: nextEmail, valid: anyValue},
	{kind: config.DetectCreditCard, minDigits: minCardDigits, next: nextCard, valid: validCard},
	{kind: config.DetectIBAN, minDigits: ibanCheckDigits, next: nextIBAN, valid: validIBAN},
	{kind: config.DetectSSN, minDigits: ssnDigits, next: nextSSN, valid: validSSN},
	{kind: config.DetectPhone, minDigits: minPhoneDigits, next: nextPhone, valid: validPhone},
	{kind: config.DetectJWT, next: nextJWT, valid: anyValue},
	{kind: config.DetectPrivateKey, next: nextPrivateKey, valid: anyValue},
	{kind: config.DetectAWSKey, next: nextAWSKey, valid: anyValue},
}

func anyValue(string) bool { return true }

func detect(enabled []detector, s string) []span {
	if len(enabled) == 0 {
		return nil
	}
	digits := countDigits(s, minCardDigits)
	var spans []span
	for _, d := range enabled {
		if digits < d.minDigits {
			continue
		}
		for from := 0; ; {
			found, ok := d.next(s, from)
			if !ok {
				break
			}
			if d.valid(s[found.start:found.end]) {
				spans = append(spans, found)
			}
			from = found.end
		}
	}
	return merge(spans)
}

func merge(spans []span) []span {
	if len(spans) < 2 {
		return spans
	}
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.start, b.start) })
	merged := spans[:1]
	for _, next := range spans[1:] {
		last := &merged[len(merged)-1]
		if next.start > last.end {
			merged = append(merged, next)
			continue
		}
		last.end = max(last.end, next.end)
	}
	return merged
}

func countDigits(s string, limit int) int {
	count := 0
	for i := 0; i < len(s) && count < limit; i++ {
		if isDigit(s[i]) {
			count++
		}
	}
	return count
}
