package rest

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	separator     = "/"
	currentFolder = "."
	parentFolder  = ".."

	formatParameter = "format"
	formatJSON      = "json"

	alphanumeric = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	sentAsIs     = alphanumeric + "-._~!$&'()*,=:@"
	hexDigits    = "0123456789ABCDEF"
	highNibble   = 4
	lowNibble    = 0xF
)

var (
	percentEncoded = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

	methodOverrides = []string{"_method", "x-http-method", "x-http-method-override", "x-method-override"}

	errControl  = errors.New("a path must not contain control characters")
	errAbove    = errors.New("a path must not lead above its root with `..`")
	errNotUTF8  = errors.New("a path must be UTF-8")
	errEncoding = errors.New("a path must be percent-encoded correctly; write a literal % as %25")
)

// target is the only form of a path that is classified and sent, so a server
// cannot be reached on a path that was read differently.
type target struct {
	segments   []string
	parameters url.Values
}

func parseTarget(raw string) (target, error) {
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return target{}, errControl
	}
	if strings.Contains(raw, "#") {
		return target{}, errors.New("a path must not contain a fragment; write a literal # as %23")
	}
	path, query, _ := strings.Cut(raw, "?")
	segments, err := parsePath(path)
	if err != nil {
		return target{}, err
	}
	// Elasticsearch splits parameters on a semicolon too; ParseQuery refuses one.
	parameters, err := url.ParseQuery(query)
	if err != nil {
		return target{}, fmt.Errorf("parse the query string of the path: %w", err)
	}
	for name := range parameters {
		if slices.Contains(methodOverrides, strings.ToLower(name)) {
			return target{}, fmt.Errorf("the parameter %q may change the method on the way; set `method` instead", name)
		}
	}
	return target{segments: segments, parameters: parameters}, nil
}

func parsePath(raw string) ([]string, error) {
	raw = strings.TrimSuffix(strings.TrimPrefix(raw, separator), separator)
	if raw == "" {
		return nil, nil
	}
	if strings.Contains(raw, ";") {
		return nil, errors.New("a path must not contain a semicolon; write a literal one as %3B")
	}
	var segments []string
	for encoded := range strings.SplitSeq(raw, separator) {
		segment, err := url.PathUnescape(encoded)
		if err != nil {
			return nil, errEncoding
		}
		switch segment {
		case "":
			return nil, errors.New("a path must not contain empty segments (//) or a full URL; the server comes from the config")
		case currentFolder:
			continue
		case parentFolder:
			if len(segments) == 0 {
				return nil, errAbove
			}
			segments = segments[:len(segments)-1]
			continue
		}
		if err := checkSegment(segment); err != nil {
			return nil, err
		}
		segments = append(segments, segment)
	}
	return segments, nil
}

func checkSegment(segment string) error {
	switch {
	case !utf8.ValidString(segment):
		return errNotUTF8
	case strings.ContainsFunc(segment, unicode.IsControl):
		return errControl
	case strings.Contains(segment, `\`):
		return errors.New("a path must not contain a backslash")
	case percentEncoded.MatchString(segment):
		return errors.New("a path must not be percent-encoded twice")
	}
	for part := range strings.SplitSeq(segment, separator) {
		if part == "" || part == currentFolder || part == parentFolder {
			return errors.New("an encoded slash (%2F) must stand between two names")
		}
	}
	return nil
}

func (t target) String() string { return encodePath(t.segments) }

func (t target) path(prefix string) string {
	path := prefix + encodePath(t.segments)
	if len(t.parameters) == 0 {
		return path
	}
	return path + "?" + t.parameters.Encode()
}

func encodePath(segments []string) string {
	if len(segments) == 0 {
		return separator
	}
	var out strings.Builder
	for _, segment := range segments {
		out.WriteString(separator)
		for i := range len(segment) {
			if c := segment[i]; strings.IndexByte(sentAsIs, c) >= 0 {
				out.WriteByte(c)
			} else {
				out.Write([]byte{'%', hexDigits[c>>highNibble], hexDigits[c&lowNibble]})
			}
		}
	}
	return out.String()
}

// checkNamesFields refuses text and binary formats: a value in them cannot be
// matched with the name of its field.
func (t target) checkNamesFields() error {
	for _, format := range t.parameters[formatParameter] {
		if !strings.EqualFold(format, formatJSON) {
			return fmt.Errorf("this source redacts fields by name, which `format=%s` hides; use `format=json` or leave it out", format)
		}
	}
	return nil
}
