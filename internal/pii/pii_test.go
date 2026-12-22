package pii

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stubbedev/ds-mcp/internal/config"
	"github.com/stubbedev/ds-mcp/internal/result"
)

func defaults(mode config.PIIMode) config.PIIRules {
	return config.PIIRules{Columns: config.DefaultPIIColumns, Detectors: config.Detectors, Mode: mode}
}

func TestColumn(t *testing.T) {
	t.Parallel()
	qualified := []string{"users.address*"}
	tests := []struct {
		name    string
		columns []string
		mode    config.PIIMode
		tables  []string
		column  string
		want    result.Action
	}{
		{"redact masks", []string{"email"}, config.PIIRedact, nil, "email", result.Mask},
		{"hash masks", []string{"email"}, config.PIIHash, nil, "email", result.Mask},
		{"drop drops", []string{"email"}, config.PIIDrop, nil, "email", result.Drop},
		{"drop keeps other columns", []string{"email"}, config.PIIDrop, nil, "id", result.Keep},
		{"no patterns", nil, config.PIIRedact, nil, "email", result.Keep},
		{"qualified on its table", qualified, config.PIIRedact, []string{"orders", "Users"}, "Address_1", result.Mask},
		{"qualified on another table", qualified, config.PIIRedact, []string{"warehouses"}, "address", result.Keep},
		{"qualified without a table", qualified, config.PIIRedact, nil, "address", result.Keep},
		{"qualified never matches a dotted name", qualified, config.PIIRedact, nil, "users.address", result.Keep},
		{"default id", config.DefaultPIIColumns, config.PIIRedact, nil, "id", result.Keep},
		{"default email", config.DefaultPIIColumns, config.PIIRedact, nil, "email", result.Mask},
		{"default password_hash", config.DefaultPIIColumns, config.PIIRedact, nil, "password_hash", result.Mask},
		{"default api_token", config.DefaultPIIColumns, config.PIIRedact, nil, "api_token", result.Mask},
		{"default street_address", config.DefaultPIIColumns, config.PIIRedact, nil, "street_address", result.Mask},
		{"default widget_count", config.DefaultPIIColumns, config.PIIRedact, nil, "widget_count", result.Keep},
		{"default table_name", config.DefaultPIIColumns, config.PIIRedact, nil, "table_name", result.Keep},
		{"name longer than the buffer", []string{"*email"}, config.PIIRedact, nil, strings.Repeat("x", 2*nameBufferLen) + "email", result.Mask},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			filter := New(config.PIIRules{Columns: tt.columns, Mode: tt.mode})
			if got := filter.Column(tt.tables, tt.column); got != tt.want {
				t.Errorf("Column(%q, %q) = %v, want %v", tt.tables, tt.column, got, tt.want)
			}
		})
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	const note = "chased a@b.co, card 4242 4242 4242 4242, rest is fine"
	const maskedNote = "chased [redacted], card [redacted], rest is fine"
	tests := []struct {
		name string
		mode config.PIIMode
		in   string
		want string
	}{
		{"redact masks only the spans", config.PIIRedact, note, maskedNote},
		{"drop redacts spans in place", config.PIIDrop, note, maskedNote},
		{"hash recorded from Rust", config.PIIHash, "mail a@b.co now", "mail sha256:80305c9bb1bb2480 now"},
		{"bare value", config.PIIRedact, email, redacted},
		{"clean text", config.PIIRedact, "nothing here", "nothing here"},
		{
			"database error", config.PIIRedact,
			`invalid input syntax for type integer: "a@b.com"`,
			`invalid input syntax for type integer: "[redacted]"`,
		},
		{
			"unlike Rust: iban whose candidate swallowed part of an email", config.PIIRedact,
			"BE68539007547034 alex@b.co", "[redacted] [redacted]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, changed := New(defaults(tt.mode)).Text(tt.in)
			if got != tt.want || changed != (tt.want != tt.in) {
				t.Errorf("Text(%q) = %q, %v, want %q", tt.in, got, changed, tt.want)
			}
		})
	}
}

func TestTextWithoutDetectors(t *testing.T) {
	t.Parallel()
	filter := New(config.PIIRules{Columns: config.DefaultPIIColumns, Mode: config.PIIRedact})
	if got, changed := filter.Text(email); changed || got != email {
		t.Errorf("Text(%q) = %q, %v, want it unchanged", email, got, changed)
	}
}

func TestMaskWithoutHash(t *testing.T) {
	t.Parallel()
	for _, mode := range []config.PIIMode{config.PIIRedact, config.PIIDrop} {
		if got := New(defaults(mode)).Mask([]byte(email)); got != redacted {
			t.Errorf("%s: Mask = %q, want %q", mode, got, redacted)
		}
	}
}

func TestHashMatchesRustBinary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, value, want string
	}{
		{"sqlite text", "a@b.c", "sha256:d648b243a3e817ea"},
		{"sqlite empty text", "", "sha256:e3b0c44298fc1c14"},
		{"sqlite non-ASCII text", "Zoë Ærø", "sha256:ad13ac45a25ee13d"},
		{"sqlite text with quotes", `say "hi"`, "sha256:f65be999baf4fcd1"},
		{"sqlite integer", "42", "sha256:73475cb40a568e8d"},
		{"sqlite negative integer", "-7", "sha256:a770d3270c9dcded"},
		{"sqlite largest integer", "9223372036854775807", "sha256:b34a1c30a715f6bf"},
		{"sqlite float", "1.5", "sha256:9f29a130438b8117"},
		{"sqlite integral float", "1.0", "sha256:d0ff5974b6aa52cf"},
		{"sqlite largest float without exponent", "1000000000000000.0", "sha256:c02731631f61648f"},
		{"sqlite large float", "1e+16", "sha256:a144838520595009"},
		{"sqlite small float", "0.00001", "sha256:661710915adfa7c4"},
		{"elasticsearch true", "true", "sha256:b5bea41b6c623f7c"},
		{"elasticsearch false", "false", "sha256:fcbcf165908dd18a"},
		{"elasticsearch unsigned integer", "18446744073709551615", "sha256:2cdb26265b4dc65e"},
		{"elasticsearch 1e2", "100.0", "sha256:43b87f618caab482"},
		{"elasticsearch array", `[1,"x"]`, "sha256:b1aafb0d4ee706f1"},
		{"elasticsearch empty object", "{}", "sha256:44136fa355b3678a"},
		{
			"elasticsearch nested object",
			`{"b":1,"a":[true,null,1.0,"Zoë <&> ` + "\u2028" + ` \u0001 /"]}`,
			"sha256:6ece25293913b599",
		},
		{
			"elasticsearch float formats",
			"[1e+16,1000000000000000.0,0.00001,0.0001,1e+21,1.7976931348623157e+308,-0.0]",
			"sha256:ca6c1ae96f4d5f44",
		},
	}
	filter := New(defaults(config.PIIHash))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := filter.Mask([]byte(tt.value)); got != tt.want {
				t.Errorf("Mask(%s) = %s, want %s", tt.value, got, tt.want)
			}
		})
	}
}

var cleanTexts = map[string]string{
	"short":     "lorem ipsum dolor sit amet",
	"timestamp": "2026-09-05 14:32:11",
	"uuid":      "550e8400-e29b-41d4-a716-446655440000",
	"near miss": "order 4242 4242 4242 4243 + x@y DE89 3704 0044 0532 0130 01 eyJ AKIA -----BEGIN CERTIFICATE-----",
	"non-ASCII": "Zoë från Århus, 联系 ٣٤٥ 2026-09-05 14:32:11",
	"64 KiB":    strings.Repeat(`{"id":9912831,"name":"Widget","at":"2026-09-05T14:32:11Z"},`, 1111),
}

func TestCleanTextDoesNotAllocate(t *testing.T) {
	filter := New(defaults(config.PIIRedact))
	for name, text := range cleanTexts {
		if allocs := testing.AllocsPerRun(10, func() {
			if _, changed := filter.Text(text); changed {
				t.Errorf("%s: clean text changed", name)
			}
		}); allocs != 0 {
			t.Errorf("%s: %v allocs, want 0", name, allocs)
		}
	}
}

func TestColumnDoesNotAllocate(t *testing.T) {
	rules := defaults(config.PIIRedact)
	rules.Columns = append([]string{"users.note*"}, rules.Columns...)
	filter := New(rules)
	tables := []string{"Orders", "Users"}
	for _, name := range []string{"Widget_Count", "Note", "E_MAIL", "Fødselsdato"} {
		if allocs := testing.AllocsPerRun(10, func() { filter.Column(tables, name) }); allocs != 0 {
			t.Errorf("%s: %v allocs, want 0", name, allocs)
		}
	}
}

func BenchmarkTextClean(b *testing.B) {
	filter := New(defaults(config.PIIRedact))
	for name, text := range cleanTexts {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				filter.Text(text)
			}
		})
	}
}

func BenchmarkTextMasked(b *testing.B) {
	filter := New(defaults(config.PIIRedact))
	b.ReportAllocs()
	for b.Loop() {
		filter.Text("chased a@b.co, card 4242 4242 4242 4242, rest is fine")
	}
}

func BenchmarkColumn(b *testing.B) {
	filter := New(defaults(config.PIIRedact))
	b.ReportAllocs()
	for b.Loop() {
		filter.Column(nil, "widget_count")
	}
}

func FuzzText(f *testing.F) {
	for _, seed := range []string{
		"", email, card, spacedCard, iban, ssn, phone, jwt, pemHeader, awsKey,
		"é" + email + "é", "٣" + card + "٣", "219-09-9999-4242 4242 4242 4242",
		"BE68539007547034 alex@b.co", "+4512345678a@b.co", "\xff" + email + "\xc3",
	} {
		f.Add(seed)
	}
	redact, hash := New(defaults(config.PIIRedact)), New(defaults(config.PIIHash))
	f.Fuzz(func(t *testing.T, s string) {
		masked, changed := redact.Text(s)
		if !changed && masked != s {
			t.Errorf("Text(%q) = %q but reports no change", s, masked)
		}
		if again, found := redact.Text(masked); found {
			t.Errorf("Text(%q) = %q, rescanned to %q", s, masked, again)
		}
		hashed, _ := hash.Text(s)
		if utf8.ValidString(s) && (!utf8.ValidString(masked) || !utf8.ValidString(hashed)) {
			t.Errorf("Text(%q) is invalid UTF-8: %q, %q", s, masked, hashed)
		}
	})
}
