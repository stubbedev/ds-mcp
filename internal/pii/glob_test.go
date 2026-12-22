package pii

import "testing"

func TestGlob(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"email", "EMail", true},
		{"email", "emails", false},
		{"*_ssn", "user_ssn", true},
		{"*_ssn", "ssn_user", false},
		{"*token*", "refresh_TOKEN_v2", true},
		{"*", "anything", true},
		{"*", "", true},
		{"", "", true},
		{"", "a", false},
		{"a**b", "ab", true},
		{"a*b", "a", false},
		{"ab*bc", "abc", false},
		{"*a*b*a*", "xaxbxax", true},
		{"*a*b*a*", "xaxbx", false},
		{"*ab*b", "ab", false},
		{"users.address_*", "users.address_line1", true},
		{"*FØDSEL*", "fødselsdato", true},
		{"*straße*", "HAUPTSTRAßE", true},
		{"*ονομας", "ΟΝΟΜΑΣ", true},
		{"ΟΝΟΜΑΣ_*", "ονομας_2", true},
		{"kİmlİk", "Kİmlİk", true},
		{"ki\u0307mlik", "KİMLIK", true},
		{"*kimlik*", "KİMLİK", false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+" on "+tt.name, func(t *testing.T) {
			t.Parallel()
			if got := compileGlob(tt.pattern).match(appendLower(nil, tt.name)); got != tt.want {
				t.Errorf("match = %v, want %v", got, tt.want)
			}
		})
	}
}
