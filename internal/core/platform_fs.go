package core

import (
	"os"
)

// Fsync forces file contents and metadata to stable storage.
func Fsync(file *os.File) error { return file.Sync() }
