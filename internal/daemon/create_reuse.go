package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	openingLockWait   = 2 * time.Minute
	settledWaitRounds = 2
	stopSettleWait    = 10 * time.Second
	stopSettlePoll    = 50 * time.Millisecond
)

// DaemonCommand is the decoded daemon command envelope used by create/reuse.
// Payload contains the command-specific JSON fields without losing optionality.
type DaemonCommand struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// CreateTarget resolves a create command's existing target session file. Missing
// files and commands without a session target intentionally return an empty path.
func CreateTarget(command DaemonCommand) (string, error) {
	if !strings.EqualFold(command.Type, "create") {
		return "", nil
	}
	var fields struct {
		SessionPath *string `json:"sessionPath"`
		NoSession   *bool   `json:"noSession"`
	}
	if err := json.Unmarshal(command.Payload, &fields); err != nil {
		return "", fmt.Errorf("decode create target: %w", err)
	}
	if fields.NoSession != nil && *fields.NoSession || fields.SessionPath == nil {
		return "", nil
	}
	path, err := ExpandTilde(*fields.SessionPath)
	if err != nil {
		return "", err
	}
	if _, err = os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return path, nil
}

type openingEntry struct {
	gate chan struct{}
	refs int
}
type openingTable struct {
	mu      sync.Mutex
	entries map[string]*openingEntry
}

var openingTables sync.Map // *Supervisor -> *openingTable

// OpeningGuard serializes creates targeting one canonical session file.
type OpeningGuard struct {
	table *openingTable
	key   string
	entry *openingEntry
	once  sync.Once
}

// OpeningGuardForCreate acquires the per-file single-flight for an existing target.
// The returned release function is idempotent; absent targets need no guard.
func (s *Supervisor) OpeningGuardForCreate(ctx context.Context, command DaemonCommand) (*OpeningGuard, error) {
	path, err := CreateTarget(command)
	if err != nil || path == "" {
		return nil, err
	}
	key := path
	if canonical, e := filepath.EvalSymlinks(path); e == nil {
		key = canonical
	}
	v, _ := openingTables.LoadOrStore(s, &openingTable{entries: map[string]*openingEntry{}})
	table := v.(*openingTable)
	table.mu.Lock()
	entry := table.entries[key]
	if entry == nil {
		entry = &openingEntry{gate: make(chan struct{}, 1)}
		entry.gate <- struct{}{}
		table.entries[key] = entry
	}
	entry.refs++
	table.mu.Unlock()
	timer := time.NewTimer(openingLockWait)
	defer timer.Stop()
	select {
	case <-entry.gate:
		return &OpeningGuard{table: table, key: key, entry: entry}, nil
	case <-ctx.Done():
	case <-timer.C:
	}
	table.mu.Lock()
	entry.refs--
	if entry.refs == 0 {
		delete(table.entries, key)
	}
	table.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("Session %q worker is starting", path)
}

// Release unlocks the file and retires the map row once no callers reference it.
func (g *OpeningGuard) Release() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		g.entry.gate <- struct{}{}
		g.table.mu.Lock()
		g.entry.refs--
		if g.entry.refs == 0 && g.table.entries[g.key] == g.entry {
			delete(g.table.entries, g.key)
		}
		g.table.mu.Unlock()
	})
}

type reuseClass uint8

const (
	reuseReady reuseClass = iota
	reuseWaitable
	reuseStopping
)

type reuseCandidate struct {
	Worker *ResidentWorker
	Class  reuseClass
}

// ClassifyReuseCandidates partitions file holders in priority order matching the
// Rust supervisor state machine: a serving resident, a potentially recovering
// resident, then one whose teardown must release the lease before launch.
func ClassifyReuseCandidates(workers []*ResidentWorker, stopping func(*ResidentWorker) bool) []reuseCandidate {
	var ready, waitable, stopped []*ResidentWorker
	for _, worker := range workers {
		if worker == nil || worker.IdentityQuarantined {
			continue
		}
		if stopping != nil && stopping(worker) {
			stopped = append(stopped, worker)
			continue
		}
		switch strings.ToLower(worker.Descriptor.Lifecycle) {
		case "ready":
			ready = append(ready, worker)
		case "stopping", "retired", "stopped":
			stopped = append(stopped, worker)
		default:
			waitable = append(waitable, worker)
		}
	}
	out := make([]reuseCandidate, 0, len(ready)+len(waitable)+len(stopped))
	for _, w := range ready {
		out = append(out, reuseCandidate{w, reuseReady})
	}
	for _, w := range waitable {
		out = append(out, reuseCandidate{w, reuseWaitable})
	}
	for _, w := range stopped {
		out = append(out, reuseCandidate{w, reuseStopping})
	}
	return out
}

// ClientOwnedCreateConflict preserves exclusivity only for explicitly client-owned creates.
func ClientOwnedCreateConflict(lifecycle, ownerClientID, clientID, liveActiveSessionID, sessionPath string) error {
	if lifecycle == "clientOwned" && ownerClientID != "" && ownerClientID != clientID {
		return fmt.Errorf("Session is already active in %s: %s", liveActiveSessionID, sessionPath)
	}
	return nil
}

// WaitForReuseHolder waits for confirmed process exit; registry removal alone does
// not prove the session lease is free. alive must be identity-aware.
func WaitForReuseHolder(ctx context.Context, alive func() (bool, error), state func() string, sessionPath string) error {
	deadline := time.NewTimer(stopSettleWait)
	defer deadline.Stop()
	ticker := time.NewTicker(stopSettlePoll)
	defer ticker.Stop()
	for {
		isAlive, err := alive()
		if err != nil {
			return err
		}
		if !isAlive {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("Session %q worker is %s", sessionPath, state())
		case <-ticker.C:
		}
	}
}
