package daemon

import (
	"strings"
	"unicode/utf8"
)

// StreamingUtf8 decodes chunks while retaining an incomplete trailing rune.
type StreamingUtf8 struct{ buffer []byte }

func (s *StreamingUtf8) DecodeChunk(data []byte) string {
	s.buffer = append(s.buffer, data...)
	var out strings.Builder
	i := 0
	for i < len(s.buffer) {
		if !utf8.FullRune(s.buffer[i:]) {
			break
		}
		r, n := utf8.DecodeRune(s.buffer[i:])
		out.WriteRune(r)
		i += n
	}
	s.buffer = append(s.buffer[:0], s.buffer[i:]...)
	return out.String()
}

func (s *StreamingUtf8) Flush() string {
	out := strings.ToValidUTF8(string(s.buffer), "�")
	s.buffer = nil
	return out
}
