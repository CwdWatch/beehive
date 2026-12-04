package core

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
)

type ImageDimensions struct {
	WidthPx  uint32
	HeightPx uint32
}

const ImageDimensionsPrefixBytes = 1024

func GetImageDimensionsPrefix(data, mimeType string, maxDecodedBytes int) *ImageDimensions {
	s := strings.TrimSpace(data)
	n := ((maxDecodedBytes + 2) / 3) * 4
	if n < len(s) {
		s = s[:n]
	}
	b, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		return nil
	}
	switch mimeType {
	case "image/png":
		if len(b) >= 24 && string(b[12:16]) == "IHDR" {
			return &ImageDimensions{binary.BigEndian.Uint32(b[16:20]), binary.BigEndian.Uint32(b[20:24])}
		}
	case "image/gif":
		if len(b) >= 10 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a") {
			return &ImageDimensions{uint32(binary.LittleEndian.Uint16(b[6:8])), uint32(binary.LittleEndian.Uint16(b[8:10]))}
		}
	case "image/jpeg":
		for i := 2; i+9 < len(b); {
			if b[i] != 255 {
				return nil
			}
			m := b[i+1]
			sof := m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc
			if sof {
				return &ImageDimensions{uint32(binary.BigEndian.Uint16(b[i+7 : i+9])), uint32(binary.BigEndian.Uint16(b[i+5 : i+7]))}
			}
			l := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
			if m == 0xd8 || m == 1 || (m >= 0xd0 && m <= 0xd7) {
				i += 2
			} else {
				i += 2 + l
			}
		}
	case "image/webp":
		if len(b) < 30 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
			return nil
		}
		switch string(b[12:16]) {
		case "VP8X":
			return &ImageDimensions{uint32(b[24]) | uint32(b[25])<<8 | uint32(b[26])<<16 + 1, uint32(b[27]) | uint32(b[28])<<8 | uint32(b[29])<<16 + 1}
		case "VP8 ":
			return &ImageDimensions{uint32(binary.LittleEndian.Uint16(b[26:28])&0x3fff) + 1, uint32(binary.LittleEndian.Uint16(b[28:30])&0x3fff) + 1}
		case "VP8L":
			bits := uint32(binary.LittleEndian.Uint16(b[21:23])) | uint32(b[23])<<16
			return &ImageDimensions{bits&0x3fff + 1, (bits>>14)&0x3fff + 1}
		}
	}
	return nil
}
