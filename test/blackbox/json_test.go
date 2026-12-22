//go:build blackbox

package blackbox

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
)

type (
	object = map[string]any
	number string
)

// anything is the golden that matches every value.
const anything = "$any"

func raw(text string) jsontext.Value { return jsontext.Value(text) }

// exactNumbers keeps 64-bit integers exact and makes 1, 1.0 and 1e0 equal.
var exactNumbers = json.WithUnmarshalers(json.UnmarshalFromFunc(func(dec *jsontext.Decoder, v *any) error {
	if dec.PeekKind() != '0' {
		return errors.ErrUnsupported
	}
	text, err := dec.ReadValue()
	if err != nil {
		return err
	}
	value, ok := new(big.Rat).SetString(string(text))
	if !ok {
		return fmt.Errorf("parse number %s", text)
	}
	*v = number(value.RatString())
	return nil
}))

func decode(text string) (any, error) {
	var v any
	if err := json.Unmarshal([]byte(text), &v, exactNumbers); err != nil {
		return nil, fmt.Errorf("decode %.200q: %w", text, err)
	}
	return v, nil
}

func encode(v any) ([]byte, error) {
	text, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode %T: %w", v, err)
	}
	return text, nil
}

func matchJSON(got, golden string) error {
	want, err := decode(golden)
	if err != nil {
		return fmt.Errorf("golden: %w", err)
	}
	have, err := decode(got)
	if err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	if err := compare("", have, want); err != nil {
		return fmt.Errorf("%w\n got: %.4000s\nwant: %.4000s", err, got, golden)
	}
	return nil
}

func compare(path string, got, want any) error {
	if want == anything {
		return nil
	}
	switch want := want.(type) {
	case object:
		have, ok := got.(object)
		if !ok {
			return fmt.Errorf("at %q: got %v, want an object", path, got)
		}
		wantKeys, haveKeys := slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(have))
		if !slices.Equal(wantKeys, haveKeys) {
			return fmt.Errorf("at %q: got keys %q, want %q", path, haveKeys, wantKeys)
		}
		for _, key := range wantKeys {
			if err := compare(path+"/"+key, have[key], want[key]); err != nil {
				return err
			}
		}
		return nil
	case []any:
		have, ok := got.([]any)
		if !ok || len(have) != len(want) {
			return fmt.Errorf("at %q: got %v, want %d items", path, got, len(want))
		}
		for i := range want {
			if err := compare(fmt.Sprintf("%s/%d", path, i), have[i], want[i]); err != nil {
				return err
			}
		}
		return nil
	default:
		if got != want {
			return fmt.Errorf("at %q: got %#v, want %#v", path, got, want)
		}
		return nil
	}
}
