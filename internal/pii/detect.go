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
}

var detectors = []detector{
	{kind: config.DetectEmail, next: nextEmail},
	{kind: config.DetectCreditCard, minDigits: minCardDigits, next: cards.next},
	{kind: config.DetectIBAN, minDigits: ibanCheckDigits, next: nextIBAN},
	{kind: config.DetectSSN, minDigits: ssnDigits, next: ssns.next},
	{kind: config.DetectPhone, minDigits: minPhoneDigits, next: nextPhone},
	{kind: config.DetectJWT, next: nextJWT},
	{kind: config.DetectPrivateKey, next: nextPrivateKey},
	{kind: config.DetectAWSKey, next: nextAWSKey},
}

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
			spans = append(spans, found)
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
		if s[i] < nonASCIIDigitLead {
			count += int(classes[s[i]] & digitClass)
		} else if _, width := nonASCIIDigit(s, i); width > 0 {
			count++
		}
	}
	return count
}
