package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ReadSemanticEdgeLedger replays only newline-terminated event rows; malformed interior rows fail closed.
func ReadSemanticEdgeLedger(path string) ([]json.RawMessage, bool, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	terminated := len(b) > 0 && b[len(b)-1] == '\n'
	lines := strings.Split(string(b), "\n")
	out := []json.RawMessage{}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if i == len(lines)-1 && !terminated {
			continue
		}
		var v json.RawMessage
		if !json.Valid([]byte(line)) {
			return nil, true, fmt.Errorf("corrupt semantic-edge ledger line %d", i+1)
		}
		v = append(v, []byte(line)...)
		out = append(out, v)
	}
	return out, true, nil
}

// AppendSemanticEdgeLedger writes one JSONL event and truncates any torn tail first.
func AppendSemanticEdgeLedger(path string, event any) error {
	b, e := json.Marshal(event)
	if e != nil {
		return fmt.Errorf("semantic-edge event not serializable: %w", e)
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return e
	}
	if st.Size() > 0 {
		var last [1]byte
		if _, e = f.ReadAt(last[:], st.Size()-1); e != nil {
			return e
		}
		if last[0] != '\n' {
			bts, e := io.ReadAll(io.NewSectionReader(f, 0, st.Size()))
			if e != nil {
				return e
			}
			cut := strings.LastIndexByte(string(bts), '\n') + 1
			if e = f.Truncate(int64(cut)); e != nil {
				return e
			}
		}
	}
	line := append(b, '\n')
	n, e := f.Write(line)
	if e != nil {
		return e
	}
	if n != len(line) {
		return fmt.Errorf("semantic-edge ledger %s: short write (%d of %d bytes)", path, n, len(line))
	}
	return nil
}
func SemanticEdgeLedgerFile(dir string) string { return filepath.Join(dir, "semantic-edges.jsonl") }
func ReadSemanticEdgeLedgerScanner(path string) ([][]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	out := [][]byte{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, append([]byte(nil), sc.Bytes()...))
	}
	return out, sc.Err()
}
