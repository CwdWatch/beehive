package types

import (
	"math"
	"testing"
)

// Expected kinds and float bits were captured from serde_json 1.0.154 without float_roundtrip.
func TestParseAuthNumber(t *testing.T) {
	tests := []struct {
		input string
		kind  byte
		bits  uint64
	}{
		{"0", 'u', 0},
		{"-0", 'f', 9223372036854775808},
		{"-1", 'i', 1},
		{"18446744073709551615", 'u', 18446744073709551615},
		{"18446744073709551616", 'f', 4895412794951729152},
		{"-9223372036854775808", 'i', 9223372036854775808},
		{"-9223372036854775809", 'f', 14114281232179134464},
		{"1.2345678901234567", 'f', 4608238818662570491},
		{"1.2345678901234568", 'f', 4608238818662570491},
		{"2.2250738585072011e-308", 'f', 4503599627370496},
		{"4e-324", 'f', 1},
		{"2e-324", 'f', 0},
		{"-1e-324", 'f', 9223372036854775808},
		{"1.7976931348623157e308", 'f', 9218868437227405311},
		{"1.7976931348623158e308", 'e', 0},
		{"1e309", 'e', 0},
		{"1e2147483648", 'e', 0},
		{"-1e-2147483648", 'f', 9223372036854775808},
		{"0e2147483648", 'f', 0},
		{"-4596070e-111", 'f', 12269235885928450057},
	}
	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			kind, integer, value, err := ParseSerdeJSONNumber(tc.input)
			if tc.kind == 'e' {
				if err == nil {
					t.Fatal("expected out of range error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := integer
			if kind == 'f' {
				got = math.Float64bits(value)
			}
			if kind != tc.kind || got != tc.bits {
				t.Fatalf("got %c %d, want %c %d", kind, got, tc.kind, tc.bits)
			}
		})
	}
}
