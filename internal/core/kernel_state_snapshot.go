package core

import "path/filepath"

const DefaultSnapshotMaxBytes uint64 = 256 * 1024 * 1024
const DefaultSnapshotMaxVariableBytes uint64 = 16 * 1024 * 1024
const kernelStateBasename = "kernel-state"

type SnapshotSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}
type SnapshotResult struct {
	Saved   []string       `json:"saved"`
	Skipped []SnapshotSkip `json:"skipped"`
	Pruned  *[]string      `json:"pruned,omitempty"`
	Bytes   uint64         `json:"bytes"`
	Path    string         `json:"path"`
}
type RestoreResult struct {
	Restored []string       `json:"restored"`
	Failed   []SnapshotSkip `json:"failed"`
	Path     string         `json:"path"`
}

func SnapshotPathIn(artifactDir string) string {
	return filepath.Join(artifactDir, kernelStateBasename+".dill")
}
func ManifestPathIn(artifactDir string) string {
	return filepath.Join(artifactDir, kernelStateBasename+".json")
}

func NewSnapshotResult(path string) SnapshotResult {
	return SnapshotResult{Saved: []string{}, Skipped: []SnapshotSkip{}, Path: path}
}
func NewRestoreResult(path string) RestoreResult {
	return RestoreResult{Restored: []string{}, Failed: []SnapshotSkip{}, Path: path}
}
