package daemon

import "testing"

func TestISOTimeRoundTripAndRejectsInvalidDates(t *testing.T) {
	for _, tc := range []struct {
		ms   uint64
		want string
	}{{0, "1970-01-01T00:00:00.000Z"}, {1709251199999, "2024-02-29T23:59:59.999Z"}, {1789516800000, "2026-09-16T00:00:00.000Z"}} {
		if got := ISOFromUnixMS(tc.ms); got != tc.want {
			t.Fatalf("ISOFromUnixMS(%d)=%q, want %q", tc.ms, got, tc.want)
		}
		got, ok := ISOToUnixMS(tc.want)
		if !ok || got != tc.ms {
			t.Fatalf("ISOToUnixMS(%q)=(%d,%v), want (%d,true)", tc.want, got, ok, tc.ms)
		}
	}
	for _, value := range []string{"2026-02-31T00:00:00Z", "2023-02-29T00:00:00Z", "2026-04-31T00:00:00Z"} {
		if _, ok := ISOToUnixMS(value); ok {
			t.Errorf("accepted impossible date %q", value)
		}
	}
}
func TestISOToUnixMSStoredTimestampForms(t *testing.T) {
	for _, value := range []string{"2024-02-29 23:59:59.999Z", "2024-02-29T23:59:59.999999Z"} {
		if got, ok := ISOToUnixMS(value); !ok || got != 1709251199999 {
			t.Errorf("ISOToUnixMS(%q) = (%d, %v)", value, got, ok)
		}
	}
	if got, ok := ISOToUnixMS("1970-01-01T00:00:00."); !ok || got != 0 {
		t.Errorf("ISOToUnixMS with trailing dot = (%d, %v)", got, ok)
	}
}

func TestNewDisplayIDHasTwelveLowercaseHexDigits(t *testing.T) {
	id := NewDisplayID()
	if len(id) != 12 {
		t.Fatalf("len=%d", len(id))
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			t.Fatalf("invalid display id %q", id)
		}
	}
}
