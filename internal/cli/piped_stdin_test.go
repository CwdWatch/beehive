package cli

import (
	"os"
	"testing"
)

func TestResolveStdinIdleTimeoutMs(t *testing.T) {
	cases := []struct {
		raw     string
		present bool
		want    uint64
	}{{"", false, 250}, {"", true, 250}, {"0", true, 0}, {"60000", true, 30000}, {"junk", true, 250}, {"125", true, 125}}
	for _, tc := range cases {
		if got := ResolveStdinIdleTimeoutMs(tc.raw, tc.present); got != tc.want {
			t.Errorf("ResolveStdinIdleTimeoutMs(%q,%t)=%d want %d", tc.raw, tc.present, got, tc.want)
		}
	}
}

func TestReadPipedStdinInvalidUTF8(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if _, err := write.Write([]byte{0xff, 0xff, 'x', 0xe2, 0x82}); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = read
	defer func() { os.Stdin = original }()
	got := ReadPipedStdin(1000)
	if got == nil || *got != "��x�" {
		t.Fatalf("got %v, want two replacements and one for incomplete suffix", got)
	}
}
