package core

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// AtomicWrite replaces a file using a private temporary file, sync and rename.
func AtomicWrite(path string, data []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(data); e != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if e = f.Sync(); e != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if e = f.Close(); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	if e = os.Rename(tmp, path); e != nil {
		_ = os.Remove(tmp)
		return e
	}
	return nil
}

// BackupSessionFile saves an existing transcript before a rewrite.
func BackupSessionFile(path string) error {
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	backup := fmt.Sprintf("%s.pre-rewrite-%d", path, time.Now().UnixMilli())
	return os.WriteFile(backup, data, 0600)
}
