package core

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"unicode/utf8"
)

type ImageDimensions struct {
	WidthPx  uint32
	HeightPx uint32
}

const ImageDimensionsPrefixBytes = 1024

// GetImageDimensionsPrefix reads dimensions from a bounded base64 prefix so large tool outputs
// do not need to be fully decoded just to render their metadata.
func GetImageDimensionsPrefix(data, mimeType string, maxDecodedBytes int) *ImageDimensions {
	if maxDecodedBytes < 0 {
		return nil
	}
	trimmed := strings.TrimSpace(data)
	groups := maxDecodedBytes / 3
	if maxDecodedBytes%3 != 0 {
		groups++
	}
	take := len(trimmed)
	if groups <= len(trimmed)/4 {
		take = groups * 4
	}
	prefix := trimmed[:take]
	if !utf8.ValidString(prefix) || strings.ContainsAny(prefix, "\r\n") {
		return nil
	}
	bytes, err := base64.StdEncoding.Strict().DecodeString(prefix)
	if err != nil {
		return nil
	}
	switch mimeType {
	case "image/png":
		return pngDimensions(bytes)
	case "image/gif":
		return gifDimensions(bytes)
	case "image/jpeg":
		return jpegDimensions(bytes)
	case "image/webp":
		return webpDimensions(bytes)
	default:
		return nil
	}
}

func pngDimensions(data []byte) *ImageDimensions {
	if len(data) < 24 || string(data[12:16]) != "IHDR" {
		return nil
	}
	return &ImageDimensions{
		WidthPx:  binary.BigEndian.Uint32(data[16:20]),
		HeightPx: binary.BigEndian.Uint32(data[20:24]),
	}
}

func gifDimensions(data []byte) *ImageDimensions {
	if len(data) < 10 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
		return nil
	}
	return &ImageDimensions{
		WidthPx:  uint32(binary.LittleEndian.Uint16(data[6:8])),
		HeightPx: uint32(binary.LittleEndian.Uint16(data[8:10])),
	}
}

func jpegDimensions(data []byte) *ImageDimensions {
	for i := 2; i+9 < len(data); {
		if data[i] != 0xff {
			return nil
		}
		marker := data[i+1]
		isSOF := marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc
		length := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if isSOF {
			return &ImageDimensions{
				WidthPx:  uint32(binary.BigEndian.Uint16(data[i+7 : i+9])),
				HeightPx: uint32(binary.BigEndian.Uint16(data[i+5 : i+7])),
			}
		}
		if marker == 0xd8 || marker == 0x01 || marker >= 0xd0 && marker <= 0xd7 {
			i += 2
		} else {
			i += 2 + length
		}
	}
	return nil
}

func littleEndianUint24(data []byte, offset int) uint32 {
	return uint32(data[offset]) | uint32(data[offset+1])<<8 | uint32(data[offset+2])<<16
}

func webpDimensions(data []byte) *ImageDimensions {
	if len(data) < 30 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil
	}
	switch string(data[12:16]) {
	case "VP8X":
		return &ImageDimensions{
			WidthPx:  littleEndianUint24(data, 24) + 1,
			HeightPx: littleEndianUint24(data, 27) + 1,
		}
	case "VP8 ":
		return &ImageDimensions{
			WidthPx:  uint32(binary.LittleEndian.Uint16(data[26:28])&0x3fff) + 1,
			HeightPx: uint32(binary.LittleEndian.Uint16(data[28:30])&0x3fff) + 1,
		}
	case "VP8L":
		bits := uint32(binary.LittleEndian.Uint16(data[21:23])) | uint32(data[23])<<16
		return &ImageDimensions{
			WidthPx:  (bits & 0x3fff) + 1,
			HeightPx: ((bits >> 14) & 0x3fff) + 1,
		}
	default:
		return nil
	}
}
