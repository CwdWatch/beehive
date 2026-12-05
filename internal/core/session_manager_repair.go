package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/csmoke66/beehive/internal/types"
)

const repairSuspicionWindowBytes = 1024 * 1024

func parsesAsJSON(line []byte) bool { return json.Valid(line) }

// tailLooksDamaged uses a bounded tail scan so clean opens do not read the file.
func tailLooksDamaged(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return true
	}
	size := info.Size()
	if size == 0 {
		return false
	}
	window := make([]byte, repairSuspicionWindowBytes)
	end := size
	for end > 0 {
		start := end - repairSuspicionWindowBytes
		if start < 0 {
			start = 0
		}
		chunk := int(end - start)
		if _, err := f.ReadAt(window[:chunk], start); err != nil {
			return true
		}
		if bytes.IndexByte(window[:chunk], 0) >= 0 {
			return true
		}
		if end == size && window[chunk-1] != '\n' {
			return true
		}
		searchEnd := chunk
		if end == size {
			searchEnd--
		}
		if position := bytes.LastIndexByte(window[:searchEnd], '\n'); position >= 0 {
			return !lastLineIsJSON(f, start+int64(position)+1, size-1)
		}
		end = start
	}
	return !lastLineIsJSON(f, 0, size-1)
}

func lastLineIsJSON(f *os.File, start, end int64) bool {
	if start == end {
		return true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return false
	}
	decoder := json.NewDecoder(io.LimitReader(f, end-start))
	if decoder.Decode(new(json.RawMessage)) != nil {
		return false
	}
	return decoder.Decode(new(json.RawMessage)) == io.EOF
}

func firstLineIsSessionHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return false
	}
	var row types.FileEntry
	return json.Unmarshal(bytes.TrimSpace(line), &row) == nil && row.Type == "session" && !row.Unknown
}

// RepairSessionJSONLDamage removes corrupt crash-tail data and recovers valid rows
// after zero-filled prefixes. Repair is attempted only for files with a valid header.
func RepairSessionJSONLDamage(path string) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return
	}
	if !tailLooksDamaged(canonical) || !firstLineIsSessionHeader(canonical) {
		return
	}
	temp := canonical + ".tmp" + strconv.Itoa(os.Getpid())
	func() {
		source, err := os.Open(canonical)
		if err != nil {
			return
		}
		defer source.Close()
		input := bufio.NewReader(source)
		output, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return
		}
		defer func() { _ = output.Close() }()
		dirty, dropped := false, false
		for {
			line, readErr := input.ReadBytes('\n')
			if len(line) == 0 && readErr != nil {
				break
			}
			terminated := len(line) > 0 && line[len(line)-1] == '\n'
			end := len(line)
			if terminated {
				end--
			}
			_, peekErr := input.Peek(1)
			if peekErr != nil && peekErr != io.EOF {
				return
			}
			last := peekErr == io.EOF
			prefix := 0
			for prefix < end && line[prefix] == 0 {
				prefix++
			}
			content := line[prefix:end]
			keep := true
			if prefix > 0 {
				dirty = true
				keep = len(content) > 0 && parsesAsJSON(content)
			} else if !terminated {
				dirty = true
				keep = len(content) > 0 && parsesAsJSON(content)
			} else if last && len(content) > 0 && !parsesAsJSON(content) {
				dirty = true
				keep = false
			}
			if keep {
				if _, err = output.Write(content); err != nil {
					return
				}
				if _, err = output.Write([]byte{'\n'}); err != nil {
					return
				}
			} else if len(content) > 0 {
				dropped = true
			}
			if readErr != nil {
				if readErr != io.EOF {
					return
				}
				break
			}
		}
		if !dirty {
			return
		}
		if err = output.Sync(); err != nil {
			return
		}
		if err = output.Close(); err != nil {
			return
		}
		if dropped {
			if err = BackupSessionFile(canonical); err != nil {
				return
			}
		}
		_ = os.Rename(temp, canonical)
	}()
	_ = os.Remove(temp)
}

// LoadSessionJSONLEntries reads valid JSONL records, repairing damage when requested.
func LoadSessionJSONLEntries(path string, repair bool) []json.RawMessage {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	if repair {
		RepairSessionJSONLDamage(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var entries []json.RawMessage
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !json.Valid(line) {
			continue
		}
		entries = append(entries, append(json.RawMessage(nil), line...))
	}
	if len(entries) == 0 {
		return nil
	}
	var header types.FileEntry
	if json.Unmarshal(entries[0], &header) != nil || header.Type != "session" || header.Unknown {
		return nil
	}
	return entries
}
