package types

import "testing"

func TestCivilTimeRoundTripAndNegativeEpoch(t *testing.T) {
	if d, ok := DaysFromCivil(2024, 2, 29); !ok || d != 19782 {
		t.Fatalf("%d %t", d, ok)
	}
	if got := IsoFromUnixMs(-1); got != "1969-12-31T23:59:59.999Z" {
		t.Fatal(got)
	}
}
