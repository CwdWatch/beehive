package core

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestPNGDimensionsPrefix(t *testing.T) {
	b := make([]byte, 24)
	copy(b, []byte{137, 'P', 'N', 'G', 13, 10, 26, 10})
	copy(b[12:], []byte("IHDR"))
	binary.BigEndian.PutUint32(b[16:20], 2)
	binary.BigEndian.PutUint32(b[20:24], 3)
	got := GetImageDimensionsPrefix(base64.StdEncoding.EncodeToString(b), "image/png", 1024)
	if got == nil || got.WidthPx != 2 || got.HeightPx != 3 {
		t.Fatalf("dimensions = %#v", got)
	}
}
