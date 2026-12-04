package core

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	PrivateFileMode os.FileMode = 0600
	PrivateDirMode  os.FileMode = 0700
)

func RestrictDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, PrivateDirMode)
}
func FileMode(path string) (os.FileMode, bool) {
	if runtime.GOOS == "windows" {
		return 0, false
	}
	s, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return s.Mode().Perm(), true
}
func IsExecutable(path string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	s, err := os.Stat(path)
	return err == nil && s.Mode().Perm()&0111 != 0
}
func RestrictOpenFile(file *os.File) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return file.Chmod(PrivateFileMode)
}
func CreateDirAllPrivate(path string) error {
	if err := os.MkdirAll(filepath.Clean(path), PrivateDirMode); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(path, PrivateDirMode)
}
