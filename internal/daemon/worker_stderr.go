package daemon

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const workerStderrTailBytes = 4096
const workerStderrRetainedFiles = 64
const workerStderrPruneProtection = 120 * time.Second

func workerStderrLogName(name string) bool {
	return strings.HasPrefix(name, "worker-") && strings.HasSuffix(name, ".stderr.log")
}
func socketLogName(name string) bool {
	stem := strings.TrimSuffix(name, ".log.1")
	if stem == name {
		stem = strings.TrimSuffix(name, ".log")
	}
	dot := strings.LastIndexByte(stem, '.')
	if dot < 0 {
		return false
	}
	hash := stem[dot+1:]
	if len(hash) != 8 {
		return false
	}
	_, err := fmt.Sscanf(hash, "%08x", new(uint32))
	return err == nil
}
func workerLogPath(agentDir, workerID string) string {
	return filepath.Join(agentDir, "logs", "worker-"+workerID+".stderr.log")
}

// pruneRetained removes the oldest expired matching logs while protecting the current log.
func pruneRetained(logsDir, keep string, matches func(string) bool) int {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return 0
	}
	type item struct {
		path     string
		modified time.Time
	}
	var logs []item
	now := time.Now()
	for _, entry := range entries {
		name := entry.Name()
		if !matches(name) {
			continue
		}
		path := filepath.Join(logsDir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		modified := info.ModTime()
		if now.Sub(modified) < workerStderrPruneProtection {
			continue
		}
		logs = append(logs, item{path, modified})
	}
	if len(logs) <= workerStderrRetainedFiles {
		return 0
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].modified.Before(logs[j].modified) })
	excess, deleted := len(logs)-workerStderrRetainedFiles, 0
	for _, entry := range logs {
		if deleted == excess {
			break
		}
		if entry.path == keep {
			continue
		}
		_ = os.Remove(entry.path)
		deleted++
	}
	return deleted
}

// PruneSocketLogs applies the shared 64-file policy to daemon socket logs.
func PruneSocketLogs(agentDir, socketPath string) int {
	keep := DaemonLogPath(socketPath, agentDir)
	return pruneRetained(filepath.Join(agentDir, "logs"), keep, socketLogName)
}

// openWorkerStderr starts a fresh per-worker log, keeps the previous run's log beside it (a crash
// or hang dump must survive the relaunch), and prunes expired old logs.
func openWorkerStderr(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		_ = os.Rename(path, strings.TrimSuffix(path, ".stderr.log")+".prev.stderr.log")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("open worker stderr log %s: %w", path, err)
	}
	pruneRetained(filepath.Dir(path), path, workerStderrLogName)
	return file, nil
}

// readWorkerStderrTail reads at most 4 KiB, dropping any leading partial line.
func readWorkerStderrTail(path string) (string, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open worker stderr log %s: %w", path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() == 0 {
		return "", nil
	}
	start := info.Size() - workerStderrTailBytes
	if start < 0 {
		start = 0
	}
	if _, err = file.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(file, workerStderrTailBytes))
	if err != nil {
		return "", err
	}
	if start > 0 {
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return strings.TrimRight(string(data), "\r\n \t"), nil
}
