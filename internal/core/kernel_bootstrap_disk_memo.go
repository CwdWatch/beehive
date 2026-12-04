package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const DiskMemoSchema uint64 = 2
const DiskMemoFile = ".runtime-probe-memo.json"
const diskMemoCap = 16

type diskMemo struct {
	Schema uint64   `json:"schema"`
	Keys   []string `json:"keys"`
}

func DiskMemoPath(venv string) string { return filepath.Join(venv, DiskMemoFile) }
func DiskMemoHit(path, key string) bool {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() {
		return false
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return false
	}
	var m diskMemo
	if json.Unmarshal(raw, &m) != nil || m.Schema != DiskMemoSchema {
		return false
	}
	for _, k := range m.Keys {
		if k == key {
			return true
		}
	}
	return false
}
func readDiskMemoKeys(path string) []string {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() {
		return nil
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil
	}
	var m diskMemo
	if json.Unmarshal(b, &m) != nil || m.Schema != DiskMemoSchema {
		return nil
	}
	return m.Keys
}
func diskMemoTmp(path string) string { return path + ".tmp." + strconv.Itoa(os.Getpid()) }
func writeDiskMemo(path string, keys []string) {
	b, e := json.Marshal(diskMemo{DiskMemoSchema, keys})
	if e != nil {
		return
	}
	tmp := diskMemoTmp(path)
	if os.WriteFile(tmp, b, 0600) != nil {
		return
	}
	if os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
	}
}
func DiskMemoWrite(path, key string) {
	keys := readDiskMemoKeys(path)
	filtered := keys[:0]
	for _, k := range keys {
		if k != key {
			filtered = append(filtered, k)
		}
	}
	keys = filtered
	if len(keys) >= diskMemoCap {
		keys = nil
	}
	keys = append(keys, key)
	writeDiskMemo(path, keys)
}
func DiskMemoInvalidate(path string) bool {
	e := os.Remove(path)
	if e == nil || os.IsNotExist(e) {
		return true
	}
	tmp := diskMemoTmp(path)
	b, _ := json.Marshal(diskMemo{DiskMemoSchema, []string{}})
	if os.WriteFile(tmp, b, 0600) == nil && os.Rename(tmp, path) == nil {
		return true
	}
	_ = os.Remove(tmp)
	return false
}
func validDiskMemoKey(key string) bool { return strings.TrimSpace(key) == key }
