package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
)

type PIIMode string

const (
	PIIRedact PIIMode = "redact"
	PIIHash   PIIMode = "hash"
	PIIDrop   PIIMode = "drop"
)

var piiModes = []PIIMode{PIIRedact, PIIHash, PIIDrop}

func (m *PIIMode) UnmarshalText(text []byte) error {
	return parseName(m, text, piiModes, "pii mode")
}

type Detector string

const (
	DetectEmail      Detector = "email"
	DetectCreditCard Detector = "credit_card"
	DetectIBAN       Detector = "iban"
	DetectSSN        Detector = "ssn"
	DetectPhone      Detector = "phone"
	DetectJWT        Detector = "jwt"
	DetectPrivateKey Detector = "private_key"
	DetectAWSKey     Detector = "aws_key"
)

var Detectors = []Detector{
	DetectEmail,
	DetectCreditCard,
	DetectIBAN,
	DetectSSN,
	DetectPhone,
	DetectJWT,
	DetectPrivateKey,
	DetectAWSKey,
}

func (d *Detector) UnmarshalText(text []byte) error {
	return parseName(d, text, Detectors, "pii value detector")
}

type PIIRules struct {
	Columns   []string   `json:"columns"`
	Detectors []Detector `json:"values"`
	Mode      PIIMode    `json:"mode"`
}

type piiSetting struct{ rules *PIIRules }

func (p *piiSetting) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var rules PIIRules
	switch dec.PeekKind() {
	case jsontext.KindNull:
		return dec.SkipValue()
	case jsontext.KindTrue, jsontext.KindFalse:
		var enabled bool
		if err := json.UnmarshalDecode(dec, &enabled); err != nil || !enabled {
			return err
		}
	default:
		if err := json.UnmarshalDecode(dec, &rules); err != nil {
			return err
		}
	}
	p.rules = rules.resolved()
	return nil
}

func (r PIIRules) resolved() *PIIRules {
	if r.Columns == nil {
		r.Columns = slices.Clone(DefaultPIIColumns)
	}
	if r.Detectors == nil {
		r.Detectors = slices.Clone(Detectors)
	}
	if len(r.Columns) == 0 && len(r.Detectors) == 0 {
		return nil
	}
	if r.Mode == "" {
		r.Mode = PIIRedact
	}
	return &r
}

var DefaultPIIColumns = []string{
	"*password*",
	"*passwd*",
	"*requirepass*",
	"*masterauth*",
	"*secret*",
	"*token*",
	"*api_key*",
	"*apikey*",
	"*private_key*",
	"*email*",
	"*phone*",
	"*mobile*",
	"*ssn*",
	"*social_security*",
	"*national_id*",
	"*passport*",
	"*credit_card*",
	"*card_number*",
	"*cvv*",
	"*iban*",
	"*date_of_birth*",
	"dob",
	"*birth_date*",
	"*first_name*",
	"*last_name*",
	"*full_name*",
	"*address*",
}
