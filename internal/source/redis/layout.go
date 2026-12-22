package redis

import (
	"slices"
	"strings"
	"unicode"
)

const (
	optionBy         = "BY"
	optionCount      = "COUNT"
	optionFields     = "FIELDS"
	optionMatch      = "MATCH"
	optionNoValues   = "NOVALUES"
	optionStore      = "STORE"
	optionWithValues = "WITHVALUES"

	hashFieldSeparator = "->"

	afterKey       = 2
	afterKeyAndArg = 3
	fieldsHeader   = 2
)

type layout func(*writer) error

func always(l layout) func(command) layout {
	return func(command) layout { return l }
}

func hashField(c command) layout {
	fields := c.from(afterKey)
	return named(fields[:min(1, len(fields))])
}

func hashFields(c command) layout { return named(c.from(afterKey)) }

func listedFields(c command) layout {
	options := c.from(afterKey)
	at := slices.IndexFunc(options, func(arg string) bool { return strings.EqualFold(arg, optionFields) })
	return named(options.from(at + fieldsHeader))
}

func sorted(c command) layout {
	var fields []string
	for i := afterKey; i < len(c)-1; i++ {
		switch c.word(i) {
		case get:
			_, field, _ := strings.Cut(c[i+1], hashFieldSeparator)
			fields = append(fields, field)
			i++
		case optionBy, optionStore:
			i++
		}
	}
	return named(fields)
}

func scannedHash(c command) layout {
	for i := afterKeyAndArg; i < len(c); i++ {
		switch c.word(i) {
		case optionNoValues:
			return (*writer).value
		case optionMatch, optionCount:
			i++
		}
	}
	return (*writer).scannedPairs
}

func randomFields(c command) layout {
	if c.word(afterKeyAndArg) == optionWithValues {
		return (*writer).pairs
	}
	return (*writer).value
}

func jsonPaths(c command) layout { return documents(pathNames(c.from(afterKey))) }

func jsonLastPath(c command) layout { return documents(pathNames(c[len(c)-1:])) }

func pathNames(paths []string) []string {
	var fields []string
	for _, path := range paths {
		fields = append(fields, strings.FieldsFunc(path, func(r rune) bool {
			return r != '_' && r != '-' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})...)
	}
	return fields
}
