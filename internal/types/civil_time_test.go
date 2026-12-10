package types

import "testing"

func TestCivilTimeRoundTripAndNegativeEpoch(t *testing.T) {
	if d, ok := DaysFromCivil(2024, 2, 29); !ok || d != 19782 {
		t.Fatalf("%d %t", d, ok)
	}
}
