package telemetry

import "testing"

func TestEpochMsISO8601(t *testing.T) {
	cases := []struct {
		millis uint64
		want   string
	}{
		{0, "1970-01-01T00:00:00.000Z"},
		{1_790_700_705_951, "2026-09-29T16:51:45.951Z"},
		{4_102_444_800_000, "2100-01-01T00:00:00.000Z"},
		{951_825_600_500, "2000-02-29T12:00:00.500Z"},
		{1 << 63, "292278994-08-17T07:12:55.808Z"},
	}
	for _, test := range cases {
		if got := EpochMs(test.millis).ISO8601(); got != test.want {
			t.Errorf("EpochMs(%d).ISO8601() = %q, want %q", test.millis, got, test.want)
		}
	}
}
