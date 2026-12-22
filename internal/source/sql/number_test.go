package sql

import "testing"

func TestFitsNumber(t *testing.T) {
	t.Parallel()

	for literal, want := range map[string]bool{
		"0": true, "-0": true, "0.000": true, "12.5000": true, "-0.1": true, "1e300": true, "1.50E-7": true,
		"-9223372036854775808": true, "18446744073709551615": true, "100000000000000000000": true,
		"922337203685477.5807": false, "170141183460469231731687303715884105727": false,
		"18446744073709551617": false, "0.12345678901234567891": false, "1e999": false, "1e-999": false,
	} {
		if got := FitsNumber(literal); got != want {
			t.Errorf("FitsNumber(%s) = %t, want %t", literal, got, want)
		}
	}
}
