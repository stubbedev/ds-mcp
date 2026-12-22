package source

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// Structured unwraps a document or command that a client sent as a JSON string.
func Structured(query jsontext.Value) jsontext.Value {
	if query.Kind() != jsontext.KindString {
		return query
	}
	var text string
	if err := json.Unmarshal(query, &text); err != nil {
		return query
	}
	inner := jsontext.Value(bytes.TrimSpace([]byte(text)))
	if !inner.IsValid() {
		return query
	}
	return inner
}
