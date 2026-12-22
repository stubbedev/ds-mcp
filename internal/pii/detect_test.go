package pii

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stubbedev/ds-mcp/internal/config"
)

const (
	email      = "a@b.co"
	card       = "4242424242424242"
	spacedCard = "4242 4242 4242 4242"
	iban       = "DE89 3704 0044 0532 0130 00"
	ssn        = "219-09-9999"
	phone      = "+45 12 34 56 78"
	jwt        = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdef"
	pemHeader  = "-----BEGIN RSA PRIVATE KEY-----"
	pemBlock   = pemHeader + "\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"
	awsKey     = "AKIAIOSFODNN7EXAMPLE"
)

func enabled(kinds ...config.Detector) []detector {
	return New(config.PIIRules{Detectors: kinds}).detectors
}

func found(detectors []detector, s string) []string {
	var values []string
	for _, f := range detect(detectors, s) {
		values = append(values, s[f.start:f.end])
	}
	return values
}

func TestEveryConfiguredDetectorIsImplemented(t *testing.T) {
	t.Parallel()
	for _, kind := range config.Detectors {
		if got := len(enabled(kind)); got != 1 {
			t.Errorf("detector %q has %d implementations, want 1", kind, got)
		}
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"email in text", "ping Alex at alex.b+x@example.co.uk about it", []string{"alex.b+x@example.co.uk"}},
		{"email in upper case", "ALEX@EXAMPLE.COM", []string{"ALEX@EXAMPLE.COM"}},
		{"email before a full stop", "mail a@b.co.", []string{email}},
		{"email drops a one-letter last label", "a@b.co.x", []string{"a@b.co"}},
		{"email after a failed at sign", "x@y a@b.co", []string{email}},
		{"spaced card", "card 4242 4242 4242 4242 charged", []string{spacedCard}},
		{"dashed card", "4242-4242-4242-4242", []string{"4242-4242-4242-4242"}},
		{"contiguous card", card, []string{card}},
		{"amex", "3782 822463 10005", []string{"3782 822463 10005"}},
		{"iban", "iban " + iban, []string{iban}},
		{"compact iban in lower case", "gb29nwbk60161331926819", []string{"gb29nwbk60161331926819"}},
		{"ssn", "ssn 219-09-9999", []string{ssn}},
		{"phone", "call +45 12 34 56 78 now", []string{phone}},
		{"phone after a stray plus", "++4512345678", []string{"+4512345678"}},
		{"aws key", "key AKIAIOSFODNN7EXAMPLE leaked", []string{awsKey}},
		{"jwt", jwt, []string{jwt}},
		{"rsa private key", pemHeader, []string{pemHeader}},
		{"private key without an algorithm", "-----BEGIN PRIVATE KEY-----", []string{"-----BEGIN PRIVATE KEY-----"}},
		{"values in text order, not detector order", ssn + " then " + email, []string{ssn, email}},
		{"database error", `invalid input syntax for type integer: "a@b.com"`, []string{"a@b.com"}},

		{"whole private key", "key: " + pemBlock + " kept", []string{pemBlock}},
		{"two private keys", pemBlock + "\n" + pemBlock, []string{pemBlock, pemBlock}},
		{"private key that is cut off", "key: " + pemHeader + "\nMIIEow", []string{pemHeader + "\nMIIEow"}},
		{"private key after a certificate", "-----BEGIN CERTIFICATE-----\nMIID\n-----END CERTIFICATE-----\n" + pemBlock, []string{pemBlock}},
		{"two ibans", "BE68 5390 0754 7034 BE71 0961 2345 6769", []string{"BE68 5390 0754 7034", "BE71 0961 2345 6769"}},
		{"iban before words", "BE68 5390 0754 7034 from Kai", []string{"BE68 5390 0754 7034"}},
		{"four digits before a card", "order 1234 " + spacedCard, []string{spacedCard}},
		{"ssn after a failed one", "666-09-9999 " + ssn, []string{ssn}},
		{"phone before a date", "+45 12345678 20261222 1400", []string{"+45 12345678"}},

		{"card with a wrong Luhn digit", "order 4242 4242 4242 4243", nil},
		{"iban with a wrong mod-97 digit", "DE89 3704 0044 0532 0130 01", nil},
		{"ssn area never issued", "666-09-9999", nil},
		{"ssn serial never issued", "219-09-0000", nil},
		{"bare digit run", "order 123456789 shipped", nil},
		{"version and build", "v1.2.3 build 20260101", nil},
		{"local phone number", "call 12345678", nil},
		{"phone with a zero country code", "+0512345678", nil},
		{"phone with too many digits", "+1234567890123456", nil},
		{"public key", "-----BEGIN PUBLIC KEY-----", nil},
		{"timestamp", "2026-09-05 14:32:11", nil},
		{"uuid", "550e8400-e29b-41d4-a716-446655440000", nil},
		{"address and port", "192.168.1.10:5432", nil},
		{"hex digest", "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6", nil},
		{"sku", "SKU-4820-119", nil},
		{"invoice", "Invoice 2026-000148 for 1.234,56 EUR", nil},
		{"url", "https://example.com/orders/9912831", nil},
		{"prose", "lorem ipsum dolor sit amet", nil},
		{"json", `{"qty": 3, "total": 4999}`, nil},
		{"diff header", "+++ diff header +++", nil},
		{"empty", "", nil},
	}
	all := enabled(config.Detectors...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := found(all, tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("found %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDetectNextToNonASCII(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"unlike 0.4: Arabic-Indic digit before a card", "٣" + card, []string{card}},
		{"unlike 0.4: Arabic-Indic digit after a card", card + "٣", []string{card}},
		{"same as 0.4: Arabic-Indic digit after a phone", "+4512345678٣", []string{"+4512345678٣"}},
		{"same as 0.4: Arabic-Indic digit completing a phone", "+45123456٧٨", []string{"+45123456٧٨"}},
		{"same as 0.4: email from punctuation after é", "é.a@b.co", []string{".a@b.co"}},
		{"same as 0.4: long s and Kelvin sign fold to letters", "ſ@\u212A.co", []string{"ſ@\u212A.co"}},
		{"same as 0.4: spaces around non-ASCII words", "é a@b.co é", []string{email}},
		{"unlike 0.4: card written in Arabic-Indic digits only", "٤٢٤٢٤٢٤٢٤٢٤٢٤٢٤٢", []string{"٤٢٤٢٤٢٤٢٤٢٤٢٤٢٤٢"}},

		{"unlike 0.4: spaced card in Devanagari digits", "कार्ड ४२४२ ४२४२ ४२४२ ४२४२", []string{"४२४२ ४२४२ ४२४२ ४२४२"}},
		{"unlike 0.4: Arabic-Indic card with a wrong Luhn digit", "٤٢٤٢٤٢٤٢٤٢٤٢٤٢٤٣", nil},
		{"unlike 0.4: phone in Arabic-Indic digits", "+٤٥ ١٢٣٤٥٦٧٨", []string{"+٤٥ ١٢٣٤٥٦٧٨"}},
		{"unlike 0.4: phone with a zero Arabic-Indic country code", "+٠٤٥١٢٣٤٥٦٧٨", nil},
		{"unlike 0.4: ssn in Arabic-Indic digits", "٢١٩-٠٩-٩٩٩٩", []string{"٢١٩-٠٩-٩٩٩٩"}},
		{"unlike 0.4: iban in full-width digits", "DE８９ ３７０４ ００４４ ０５３２ ０１３０ ００", []string{"DE８９ ３７０４ ００４４ ０５３２ ０１３０ ００"}},
		{"unlike 0.4: é before an email", "é" + email, []string{email}},
		{"unlike 0.4: é before a dotted email", "éalex.b@x.co", []string{"alex.b@x.co"}},
		{"unlike 0.4: é after an email", email + "é", []string{email}},
		{"unlike 0.4: CJK around an email", "联系" + email + "谢谢", []string{email}},
		{"unlike 0.4: é around a card", "é" + spacedCard + "é", []string{spacedCard}},
		{"unlike 0.4: é around an iban", "é" + iban + "é", []string{iban}},
		{"unlike 0.4: é around an ssn", "é" + ssn + "é", []string{ssn}},
		{"unlike 0.4: é around an aws key", "é" + awsKey + "é", []string{awsKey}},
		{"unlike 0.4: é before a jwt", "é" + jwt, []string{jwt}},
		{"unlike 0.4: Arabic-Indic digits around an email", "٣" + email + "٣", []string{email}},
		{"unlike 0.4: Arabic-Indic digits around an ssn", "٣" + ssn + "٣", []string{ssn}},
		{"unlike 0.4: Arabic-Indic digits around a spaced card", "٣" + spacedCard, []string{spacedCard}},
	}
	all := enabled(config.Detectors...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := found(all, tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("found %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()
	got := merge([]span{{20, 22}, {3, 9}, {0, 5}, {9, 10}})
	if want := []span{{0, 10}, {20, 22}}; !slices.Equal(got, want) {
		t.Errorf("merge = %v, want %v", got, want)
	}
}

func TestDetectorsCanBeSelected(t *testing.T) {
	t.Parallel()
	const s = "a@b.co and +4512345678"
	if got := found(enabled(config.DetectEmail), s); !slices.Equal(got, []string{email}) {
		t.Errorf("email only found %q", got)
	}
	if got := found(enabled(), s); got != nil {
		t.Errorf("no detectors found %q", got)
	}
}

var patterns = map[config.Detector]*regexp.Regexp{
	config.DetectEmail:      regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`),
	config.DetectCreditCard: regexp.MustCompile(`\b(?:\d{13,19}|\d{4}[ \-]\d{4}[ \-]\d{4}[ \-]\d{1,4}|\d{4}[ \-]\d{6}[ \-]\d{5})\b`),
	config.DetectIBAN:       regexp.MustCompile(`(?i)\b[a-z]{2}\d{2}(?:[ ]?[a-z0-9]{4}){2,7}(?:[ ]?[a-z0-9]{1,3})?\b`),
	config.DetectSSN:        regexp.MustCompile(`\b\d{3}[ \-]\d{2}[ \-]\d{4}\b`),
	config.DetectPhone:      regexp.MustCompile(`\+\d[\d \-().]{7,17}\d`),
	config.DetectJWT:        regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]{4,}`),
	config.DetectPrivateKey: regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----(?:.*?-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|.*)`),
	config.DetectAWSKey:     regexp.MustCompile(`\b(?:AKIA|ASIA|AIDA|AROA)[0-9A-Z]{16}\b`),
}

var validators = map[config.Detector]func(string) bool{
	config.DetectCreditCard: validCard,
	config.DetectIBAN:       validIBAN,
	config.DetectSSN:        validSSN,
	config.DetectPhone:      validPhone,
}

func FuzzDetectorsMatchTheirPatternsOnASCII(f *testing.F) {
	for _, seed := range []string{
		email + " " + iban, spacedCard + "-" + ssn, phone + " " + jwt, pemHeader + awsKey, pemBlock + pemBlock,
		"a@b.co.x_y %.-@..co", "GB29 NWBK 6016 1331 9268 19 is mine", "3782-822463-10005",
		"-eyJaaaa.eyJbbbb.cccc.dddd", "-----BEGIN  PRIVATE KEY----------BEGIN EC PRIVATE KEY-----",
	} {
		f.Add(seed)
	}
	whole := map[config.Detector]*regexp.Regexp{}
	for kind := range validators {
		whole[kind] = regexp.MustCompile("^(?:" + patterns[kind].String() + ")$")
	}
	f.Fuzz(func(t *testing.T, s string) {
		if strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) {
			t.Skip()
		}
		for _, d := range detectors {
			var got []span
			for from := 0; ; {
				next, ok := d.next(s, from)
				if !ok {
					break
				}
				got = append(got, next)
				from = next.end
			}
			var want []span
			for _, match := range patterns[d.kind].FindAllStringIndex(s, -1) {
				want = append(want, span{match[0], match[1]})
			}
			valid, checked := validators[d.kind]
			if !checked {
				if !slices.Equal(got, want) {
					t.Errorf("%s in %q: spans %v, want %v", d.kind, s, got, want)
				}
				continue
			}
			for _, g := range got {
				if value := s[g.start:g.end]; !whole[d.kind].MatchString(value) || !valid(value) {
					t.Errorf("%s in %q: %q is none", d.kind, s, value)
				}
			}
			for _, w := range want {
				overlaps := func(g span) bool { return g.start < w.end && w.start < g.end }
				if valid(s[w.start:w.end]) && !slices.ContainsFunc(got, overlaps) {
					t.Errorf("%s in %q: spans %v lack %v", d.kind, s, got, w)
				}
			}
		}
	})
}

func TestDigitsOfEveryScript(t *testing.T) {
	t.Parallel()
	count := 0
	for r := range rune(unicode.MaxRune + 1) {
		if value, width := digitValue(string(r), 0); (width > 0) != unicode.Is(unicode.Nd, r) {
			t.Fatalf("%U: value %d, width %d", r, value, width)
		} else if width > 0 {
			if value != count%decimalBase {
				t.Fatalf("%U has the value %d", r, value)
			}
			count++
		}
	}
}
