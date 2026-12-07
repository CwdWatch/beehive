package types

import (
	"math"
	"testing"
)

func TestFormatAuthFloat(t *testing.T) {
	tests := []struct {
		value float64
		want  string
	}{
		{0, "0.0"}, {math.Copysign(0, -1), "-0.0"},
		{1, "1.0"}, {1e-5, "0.00001"}, {1e-6, "1e-6"},
		{1e15, "1000000000000000.0"}, {1e16, "1e+16"},
		{math.SmallestNonzeroFloat64, "5e-324"},
		{math.MaxFloat64, "1.7976931348623157e+308"},
		{1.2345678901234567, "1.2345678901234567"},
	}
	for _, tt := range tests {
		if got := formatSerdeJSONFloat(tt.value); got != tt.want {
			t.Errorf("formatSerdeJSONFloat(%g) = %q, want %q", tt.value, got, tt.want)
		}
	}
}
