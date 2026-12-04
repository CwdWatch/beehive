//go:build windows

package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type workflowDirectory struct {
	root     *os.Root
	operator bool
}

func openWorkflowDirectory(path string, operator bool) (*workflowDirectory, error) {
	if operator {
		return nil, fmt.Errorf("operator workflow root rejected: Windows ACL validation is unavailable")
	}
	r, e := os.OpenRoot(path)
	if e != nil {
		return nil, e
	}
	return &workflowDirectory{root: r}, nil
}
func (d *workflowDirectory) Close() error { return d.root.Close() }
func (d *workflowDirectory) openDir(name string, create bool) (*workflowDirectory, error) {
	if !safeWorkflowRelative(name) {
		return nil, fs.ErrPermission
	}
	if create {
		if e := d.root.MkdirAll(name, 0700); e != nil {
			return nil, e
		}
	}
	r, e := d.root.OpenRoot(name)
	if e != nil {
		return nil, e
	}
	return &workflowDirectory{root: r, operator: d.operator}, nil
}
func (d *workflowDirectory) contains(name string) (bool, error) {
	if !safeWorkflowRelative(name) {
		return false, fs.ErrPermission
	}
	_, e := d.root.Lstat(name)
	if e == nil {
		return true, nil
	}
	if os.IsNotExist(e) {
		return false, nil
	}
	return false, e
}
func (d *workflowDirectory) openFile(name string) (*os.File, error) {
	if !safeWorkflowRelative(name) {
		return nil, fs.ErrPermission
	}
	info, e := d.root.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("workflow path is not a regular file")
	}
	return d.root.Open(name)
}
func (d *workflowDirectory) publish(name string, contents []byte) error {
	if !safeWorkflowRelative(name) {
		return fs.ErrPermission
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return e
	}
	tmp := filepath.Join(filepath.Dir(name), ".workflow-"+hex.EncodeToString(nonce[:])+".tmp")
	f, e := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, writeErr := f.Write(contents)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		_ = d.root.Remove(tmp)
		return writeErr
	}
	if syncErr != nil {
		_ = d.root.Remove(tmp)
		return syncErr
	}
	if closeErr != nil {
		_ = d.root.Remove(tmp)
		return closeErr
	}
	if e = d.root.Link(tmp, name); e != nil {
		_ = d.root.Remove(tmp)
		return e
	}
	return d.root.Remove(tmp)
}
func (d *workflowDirectory) forEachFile(visit func(string)) error {
	dir, e := d.root.Open(".")
	if e != nil {
		return e
	}
	defer dir.Close()
	entries, e := dir.ReadDir(-1)
	if e != nil {
		return e
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		visit(name)
	}
	return nil
}
func safeWorkflowRelative(name string) bool {
	return name != "" && !filepath.IsAbs(name) && !strings.HasPrefix(filepath.Clean(name), ".."+string(filepath.Separator)) && filepath.Clean(name) != ".."
}
