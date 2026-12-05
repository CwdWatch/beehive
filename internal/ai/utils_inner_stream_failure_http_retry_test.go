package ai

import "testing"

func TestParseRetryAfterMS(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		want    uint64
		ok      bool
	}{
		{"millisecond header wins", map[string]string{"Retry-After-Ms": "12.9", "Retry-After": "5"}, 12, true},
		{"seconds", map[string]string{"retry-after": "1.5"}, 1500, true},
		{"past date", map[string]string{"retry-after": "Sun, 06 Nov 1994 08:49:37 GMT"}, 0, true},
		{"invalid", map[string]string{"retry-after": "soon"}, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseRetryAfterMS(tc.headers)
			if (got != nil) != tc.ok {
				t.Fatalf("got %v, want present=%v", got, tc.ok)
			}
			if got != nil && *got != tc.want {
				t.Fatalf("got %d, want %d", *got, tc.want)
			}
		})
	}
}
func TestRetryDateCivilConversion(t *testing.T) {
	got, ok := parseRetryHTTPDate("Sun, 06 Nov 1994 08:49:37 GMT")
	if !ok || got != 784111777000 {
		t.Fatalf("got %d, %v", got, ok)
	}
}
