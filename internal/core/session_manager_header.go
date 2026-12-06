package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

// SessionHeaderMetadata contains session metadata stored on the first JSONL line.
type SessionHeaderMetadata struct {
	ID            string  `json:"id,omitempty"`
	CWD           string  `json:"cwd,omitempty"`
	ParentSession *string `json:"parentSession,omitempty"`
	RLMDepth      *uint64 `json:"rlmDepth,omitempty"`
}

// ReadSessionHeader reads a session header, returning false for invalid or absent files.
func ReadSessionHeader(path string) (SessionHeaderMetadata, bool) {
	f, e := os.Open(path)
	if e != nil {
		return SessionHeaderMetadata{}, false
	}
	defer f.Close()
	line, e := bufio.NewReader(f).ReadBytes('\n')
	if e != nil && e != io.EOF {
		return SessionHeaderMetadata{}, false
	}
	var h types.SessionHeader
	if !utf8.Valid(line) || json.Unmarshal(line, &h) != nil {
		return SessionHeaderMetadata{}, false
	}
	return SessionHeaderMetadata{ID: h.ID, CWD: h.Cwd, ParentSession: h.ParentSession, RLMDepth: h.RlmDepth}, true
}

// ValidRLMDepth rejects the overflow sentinel used to represent invalid depth.
func ValidRLMDepth(v *uint64) bool { return v != nil && *v < ^uint64(0) }

// RootRLMDepthFromEnv reads the root agent depth; an empty or absent value is zero.
func RootRLMDepthFromEnv() (uint64, error) {
	value, present := os.LookupEnv("RLM_DEPTH")
	if !present || value == "" {
		return 0, nil
	}
	depth, err := strconv.ParseUint(value, 10, 64)
	if err != nil || depth == ^uint64(0) {
		return 0, fmt.Errorf("RLM_DEPTH must be a non-negative integer")
	}
	return depth, nil
}

// ResolveSessionRLMDepth returns a valid persisted depth or the root default.
func ResolveSessionRLMDepth(header SessionHeaderMetadata) uint64 {
	if ValidRLMDepth(header.RLMDepth) {
		return *header.RLMDepth
	}
	return 0
}
