package sql

import "testing"

func TestTrimFraction(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"03:04:05":                 "03:04:05",
		"03:04:05.000000":          "03:04:05",
		"03:04:05.1":               "03:04:05.100",
		"03:04:05.123400":          "03:04:05.123400",
		"03:04:05.1234567":         "03:04:05.123456700",
		"-100:00:01.50":            "-100:00:01.500",
		"2026-01-02 03:04:05.1 BC": "2026-01-02 03:04:05.100 BC",
	} {
		if got := TrimFraction(text); got != want {
			t.Errorf("TrimFraction(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestUTCTimestamp(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"2026-01-02 03:04:05":        "2026-01-02T03:04:05+00:00",
		"2026-01-02 03:04:05.120000": "2026-01-02T03:04:05.120+00:00",
		"0000-00-00 00:00:00":        "0000-00-00 00:00:00",
		"2026-01-00 00:00:00":        "2026-01-00 00:00:00",
		"infinity":                   "infinity",
	} {
		if got := UTCTimestamp(text); got != want {
			t.Errorf("UTCTimestamp(%q) = %q, want %q", text, got, want)
		}
	}
}
