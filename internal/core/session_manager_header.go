package core

import (
	"bufio"
	"encoding/json"
	"os"
)

// SessionHeader contains session metadata stored on the first JSONL line.
type SessionHeader struct {
	ID       string  `json:"id,omitempty"`
	CWD      string  `json:"cwd,omitempty"`
	RLMDepth *uint64 `json:"rlmDepth,omitempty"`
}

// ReadSessionHeader reads a session header, returning false for invalid or absent files.
func ReadSessionHeader(path string) (SessionHeader, bool) {
	f, e := os.Open(path)
	if e != nil {
		return SessionHeader{}, false
	}
	defer f.Close()
	var h SessionHeader
	e = json.NewDecoder(bufio.NewReader(f)).Decode(&h)
	return h, e == nil
}
func validRLMDepth(v *uint64) bool { return v != nil && *v < ^uint64(0) }
