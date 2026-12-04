package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// WriteSessionJSONL writes a linearized session snapshot (header followed by entries) atomically.
func WriteSessionJSONL(path string, header json.RawMessage, entries []json.RawMessage) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".session-export-*")
	if err != nil {
		return fmt.Errorf("create session export: %w", err)
	}
	temp := file.Name()
	ok := false
	defer func() {
		file.Close()
		if !ok {
			_ = os.Remove(temp)
		}
	}()
	writer := bufio.NewWriter(file)
	if _, err = writer.Write(header); err == nil {
		err = writer.WriteByte('\n')
	}
	for _, entry := range entries {
		if err != nil {
			break
		}
		_, err = writer.Write(entry)
		if err == nil {
			err = writer.WriteByte('\n')
		}
	}
	if err == nil {
		err = writer.Flush()
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write session export: %w", err)
	}
	if err = os.Rename(temp, path); err != nil {
		return fmt.Errorf("publish session export: %w", err)
	}
	ok = true
	return nil
}
