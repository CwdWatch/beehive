package core

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestImageDimensionsFormatsAndBoundedPrefix(t *testing.T) {
	gif := make([]byte, 10)
	copy(gif, "GIF89a")
	binary.LittleEndian.PutUint16(gif[6:8], 2)
	binary.LittleEndian.PutUint16(gif[8:10], 3)

	jpeg := []byte{0xff, 0xd8, 0xff, 0xc0, 0, 8, 8, 0, 3, 0, 2, 0, 0}

	webp := func(kind string) []byte {
		b := make([]byte, 30)
		copy(b, "RIFF")
		copy(b[8:], "WEBP")
		copy(b[12:], kind)
		return b
	}
	vp8x := webp("VP8X")
	vp8x[24], vp8x[25], vp8x[26] = 43, 1, 0  // 300 - 1
	vp8x[27], vp8x[28], vp8x[29] = 143, 1, 0 // 400 - 1
	vp8 := webp("VP8 ")
	binary.LittleEndian.PutUint16(vp8[26:28], 299)
	binary.LittleEndian.PutUint16(vp8[28:30], 399)
	vp8l := webp("VP8L")
	packed := uint32(299) | uint32(399)<<14
	binary.LittleEndian.PutUint16(vp8l[21:23], uint16(packed))
	vp8l[23] = byte(packed >> 16)

	for _, tc := range []struct {
		name, mime string
		data       []byte
		width      uint32
		height     uint32
	}{
		{"gif", "image/gif", gif, 2, 3},
		{"jpeg", "image/jpeg", jpeg, 2, 3},
		{"webp extended", "image/webp", vp8x, 300, 400},
		{"webp lossy", "image/webp", vp8, 300, 400},
		{"webp lossless", "image/webp", vp8l, 300, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := GetImageDimensionsPrefix(base64.StdEncoding.EncodeToString(tc.data), tc.mime, 1024)
			if got == nil || got.WidthPx != tc.width || got.HeightPx != tc.height {
				t.Fatalf("dimensions = %#v, want %dx%d", got, tc.width, tc.height)
			}
		})
	}

	prefix := make([]byte, 1024)
	copy(prefix, gif)
	encoded := base64.StdEncoding.EncodeToString(prefix) + "invalid-tail"
	got := GetImageDimensionsPrefix(encoded, "image/gif", 10)
	if got == nil || got.WidthPx != 2 || got.HeightPx != 3 {
		t.Fatalf("bounded-prefix dimensions = %#v", got)
	}
	withInnerNewline := encoded[:4] + "\n" + encoded[4:]
	if got := GetImageDimensionsPrefix(withInnerNewline, "image/gif", 10); got != nil {
		t.Fatalf("accepted whitespace inside base64 prefix: %#v", got)
	}
	if got := GetImageDimensionsPrefix(encoded, "image/gif", -1); got != nil {
		t.Fatalf("accepted negative decode bound: %#v", got)
	}
	if got := GetImageDimensionsPrefix(encoded, "image/bmp", 1024); got != nil {
		t.Fatalf("accepted unsupported MIME type: %#v", got)
	}
}
