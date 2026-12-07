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
		rest := s.buffer[i:]
		if !utf8.FullRune(rest) {
			break
		}
		r, n := utf8.DecodeRune(rest)
		if r == utf8.RuneError && n == 1 {
			// Consume the valid prefix of an interrupted sequence as one error.
			for n < len(rest) && !utf8.FullRune(rest[:n+1]) {
				n++
			}
		}
		out.WriteRune(r)
		i += n
	}
	s.buffer = append(s.buffer[:0], s.buffer[i:]...)
	return out.String()
}

func (s *StreamingUtf8) Flush() string {
	if len(s.buffer) == 0 {
		return ""
	}
	s.buffer = nil
	return string(utf8.RuneError)
}
