//go:build !windows

package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// workflowDirectory anchors all child operations to an already-open directory.
// Root methods prevent path traversal from escaping this directory.
type workflowDirectory struct {
	root     *os.Root
	operator bool
}

func openWorkflowDirectory(path string, operator bool) (*workflowDirectory, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	d := &workflowDirectory{root: root, operator: operator}
	if operator {
		info, err := root.Stat(".")
		if err != nil {
			root.Close()
			return nil, err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 {
			root.Close()
			return nil, fmt.Errorf("operator workflow paths must be root-owned and not group/world-writable")
		}
	}
	return d, nil
}

func (d *workflowDirectory) Close() error { return d.root.Close() }

func (d *workflowDirectory) openDir(name string, create bool) (*workflowDirectory, error) {
	info, err := d.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err = d.root.Mkdir(name, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		info, err = d.root.Lstat(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("workflow path must be a directory, not a link")
	}
	child, err := d.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	out := &workflowDirectory{root: child, operator: d.operator}
	if d.operator {
		info, err := child.Stat(".")
		st, ok := info.Sys().(*syscall.Stat_t)
		if err != nil || !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 {
			child.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("operator workflow paths must be root-owned and not group/world-writable")
		}
	}
	return out, nil
}

func (d *workflowDirectory) contains(name string) (bool, error) {
	_, err := d.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (d *workflowDirectory) openFile(name string) (*os.File, error) {
	info, err := d.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("workflow entries must be regular files, not links")
	}
	f, err := d.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err = f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("workflow entries must be regular files")
	}
	if d.operator {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 {
			f.Close()
			return nil, fmt.Errorf("operator workflow paths must be root-owned and not group/world-writable")
		}
	}
	return f, nil
}

func (d *workflowDirectory) publish(name string, contents []byte) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".workflow-" + hex.EncodeToString(nonce[:]) + ".tmp"
	f, err := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(contents)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = d.root.Link(tmp, name)
	}
	if err := d.root.Remove(tmp); writeErr == nil && err != nil {
		writeErr = err
	}
	return writeErr
}

func (d *workflowDirectory) forEachFile(visit func(string)) error {
	dir, err := d.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		info, err := d.root.Lstat(entry.Name())
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			visit(entry.Name())
		}
	}
	return nil
}
