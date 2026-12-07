package cli

import (
	"io"
	"os"
	"testing"
)

func TestIncidentUsageErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"incident", "--bad"}, "Error: Unknown option for incident: --bad\nRun \"beehive help incident\" for usage.\n"},
		{[]string{"incident", "--since", "2025-01-01", "--until", "2024-01-01"}, "Error: --until must be after --since.\nRun \"beehive help incident\" for usage.\n"},
	}
	for _, tc := range cases {
		t.Run(tc.args[1], func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stderr
			os.Stderr = w
			code := MainWithRuntime(tc.args, nil)
			os.Stderr = old
			w.Close()
			out, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if code != 1 || string(out) != tc.want {
				t.Fatalf("code = %d, stderr = %q; want 1, %q", code, out, tc.want)
			}
		})
	}
}
