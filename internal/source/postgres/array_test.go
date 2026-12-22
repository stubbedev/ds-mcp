package postgres

import (
	"context"
	"net"
	"testing"

	"github.com/stubbedev/ds-mcp/internal/result"
)

type hangingDialer struct{}

func (hangingDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (hangingDialer) Close() error { return nil }

func render(t *testing.T, write typeWriter, text string) (string, error) {
	t.Helper()
	out := result.New(nil)
	defer out.Release()
	if err := write(out, []byte(text)); err != nil {
		return "", err
	}
	value, err := out.Finish(nil)
	return string(value), err
}

func TestArrays(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`{}`:                    `[]`,
		`{a}`:                   `["a"]`,
		`{a,NULL,"NULL",null}`:  `["a",null,"NULL","null"]`,
		`{"","a b","x,y","{}"}`: `["","a b","x,y","{}"]`,
		`{"q\"\\w",é}`:          `["q\"\\w","é"]`,
		`{{a,b},{c,NULL}}`:      `[["a","b"],["c",null]]`,
		`[0:1]={a,b}`:           `["a","b"]`,
		`[1:1][0:1]={{a,b}}`:    `[["a","b"]]`,
	} {
		if got, err := render(t, arrayWriter(writeText, ','), text); err != nil || got != want {
			t.Errorf("%s = %s, %v, want %s", text, got, err, want)
		}
	}
	for _, text := range []string{`a`, `{`, `{a`, `{a,`, `{a}b`, `{"a`, `{"a\`, `{,}`, `{a}}`, `[1:1]`} {
		if got, err := render(t, arrayWriter(writeText, ','), text); err == nil {
			t.Errorf("%s = %s, want an error", text, got)
		}
	}
}

func TestTimestamptz(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"2026-01-02 01:04:05+00":      `"2026-01-02T01:04:05+00:00"`,
		"2026-01-02 01:04:05.12+00":   `"2026-01-02T01:04:05.120+00:00"`,
		"2026-01-02 03:04:05+02":      `"2026-01-02T01:04:05+00:00"`,
		"2026-01-02 03:04:05.5+05:30": `"2026-01-01T21:34:05.500+00:00"`,
		"2026-01-01 23:04:05-02":      `"2026-01-02T01:04:05+00:00"`,
		"infinity":                    `"infinity"`,
		"-infinity":                   `"-infinity"`,
		"0044-03-15 12:00:00+00 BC":   `"0044-03-15 12:00:00+00 BC"`,
	} {
		if got, err := render(t, writeTimestamptz, text); err != nil || got != want {
			t.Errorf("%s = %s, %v, want %s", text, got, err, want)
		}
	}
}
