// Package pii decides which columns hold personal data and masks it.
package pii

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

const (
	redacted      = "[redacted]"
	hashPrefix    = "sha256:"
	hashedBytes   = 8
	qualifier     = '.'
	nameBufferLen = 128
)

var _ result.Redactor = (*Filter)(nil)

type Filter struct {
	mode      config.PIIMode
	names     []glob
	qualified []glob
	detectors []detector
}

func New(rules config.PIIRules) *Filter {
	f := &Filter{mode: rules.Mode}
	for _, pattern := range rules.Columns {
		if strings.ContainsRune(pattern, qualifier) {
			f.qualified = append(f.qualified, compileGlob(pattern))
		} else {
			f.names = append(f.names, compileGlob(pattern))
		}
	}
	for _, d := range detectors {
		if slices.Contains(rules.Detectors, d.kind) {
			f.detectors = append(f.detectors, d)
		}
	}
	return f
}

func (f *Filter) Column(tables []string, name string) result.Action {
	if !f.matches(tables, name) {
		return result.Keep
	}
	if f.mode == config.PIIDrop {
		return result.Drop
	}
	return result.Mask
}

func (f *Filter) matches(tables []string, name string) bool {
	var buffer [nameBufferLen]byte
	if matchAny(f.names, appendLower(buffer[:0], name)) {
		return true
	}
	if len(f.qualified) == 0 {
		return false
	}
	for _, table := range tables {
		lowered := append(appendLower(buffer[:0], table), qualifier)
		if matchAny(f.qualified, appendLower(lowered, name)) {
			return true
		}
	}
	return false
}

func (f *Filter) Mask(value []byte) string {
	if f.mode != config.PIIHash {
		return redacted
	}
	digest := sha256.Sum256(value)
	return hashPrefix + hex.EncodeToString(digest[:hashedBytes])
}

func (f *Filter) Text(s string) (string, bool) {
	spans := detect(f.detectors, s)
	if len(spans) == 0 {
		return s, false
	}
	var out strings.Builder
	out.Grow(len(s))
	f.writeMasked(&out, s, spans)
	return out.String(), true
}

// Masking a span can uncover a value that a failed candidate of another
// detector had swallowed, so the text between spans is scanned again.
func (f *Filter) writeMasked(out *strings.Builder, s string, spans []span) {
	cursor := 0
	for _, found := range spans {
		f.writeGap(out, s[cursor:found.start])
		out.WriteString(f.Mask([]byte(s[found.start:found.end])))
		cursor = found.end
	}
	f.writeGap(out, s[cursor:])
}

func (f *Filter) writeGap(out *strings.Builder, gap string) {
	spans := detect(f.detectors, gap)
	if len(spans) == 0 {
		out.WriteString(gap)
		return
	}
	f.writeMasked(out, gap, spans)
}
