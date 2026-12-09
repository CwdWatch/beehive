package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// Supervisor is the daemon process coordinator. Its durable state is kept under
// descriptorDir; workers and clients are supervised for the lifetime of Run.
type Supervisor struct {
	options                    SupervisorOptions
	descriptorDir              string
	mu                         sync.Mutex
	listener                   net.Listener
	closed                     bool
	registry                   *SessionRegistry
	events                     chan json.RawMessage
	subscribers                *SessionSubscribers
	clientConnections          map[string]string
	shuttingDown               atomic.Bool
	shutdownStarted            atomic.Bool
	launchDrain                admissionDrain
	acceptExit                 atomic.Bool
	shutdownNotify             chan struct{}
	adoptionDone               chan struct{}
	adoptionErr                error
	openingFiles               map[string]*sync.Mutex
	pendingSessionNames        map[string]struct{}
	inputPauses                *SupervisorPauseTable
	boundSocketIdentity        os.FileInfo
	sessionBindings            *sessionBindingTable
	log                        *RotatingLog
	telemMu                    sync.Mutex
	telem                      *TelemetryClient
	daemonEventCountsMu        sync.Mutex
	daemonEventCounts          DaemonEventCounts
	rlmLedgerMu                sync.Mutex
	rlmLedger                  *RLMChildLedger
	lastPublishedRosterMu      sync.Mutex
	lastPublishedRoster        map[string]json.RawMessage
	rosterMu                   sync.Mutex
	roster                     *AgentRoster
	pendingRegistrationSeedsMu sync.Mutex
	pendingRegistrationSeeds   []supervisorTrackedTask
	passiveCatalog             *PassiveCatalog
	compactionJournal          *TerminalCompactionJournal
}

// NewSupervisor prepares the descriptor and agent directories and persists
// enough configuration for a successor daemon to recover this supervisor.
func NewSupervisor(options SupervisorOptions) (*Supervisor, error) {
	descriptorDir := filepath.Join(options.AgentDir, "daemon-workers", HashKey(options.SocketPath, 12))
	if err := EnsureDir(descriptorDir); err != nil {
		return nil, fmt.Errorf("create supervisor descriptor directory: %w", err)
	}
	if err := EnsureDir(options.AgentDir); err != nil {
		return nil, fmt.Errorf("create agent directory: %w", err)
	}
	config := PersistedSupervisorConfig{Version: 1, SocketPath: options.SocketPath}
	configPath := filepath.Join(descriptorDir, SupervisorConfigFileName)
	if previous := LoadSupervisorConfig(configPath, options.SocketPath); previous != nil {
		config.Bindings = previous.Bindings
	} else if _, err := os.Stat(configPath); err == nil {
		return nil, fmt.Errorf("invalid supervisor config %s", configPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read supervisor config: %w", err)
	}
	sessionsDir, err := SessionsDir(options.AgentDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sessions directory: %w", err)
	}
	config.DefaultSessionDir = &sessionsDir
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode supervisor config: %w", err)
	}
	temporary, err := os.CreateTemp(descriptorDir, ".supervisor-config-*")
	if err != nil {
		return nil, fmt.Errorf("create supervisor config temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return nil, fmt.Errorf("restrict supervisor config: %w", err)
	}
	if _, err := temporary.Write(encoded); err != nil {
		temporary.Close()
		return nil, fmt.Errorf("write supervisor config: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return nil, fmt.Errorf("close supervisor config: %w", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(descriptorDir, "supervisor-config")); err != nil {
		return nil, fmt.Errorf("persist supervisor config: %w", err)
	}
	s := &Supervisor{
		options: options, descriptorDir: descriptorDir,
		registry: NewSessionRegistry(), events: make(chan json.RawMessage, 256),
		subscribers: NewSessionSubscribers(), clientConnections: make(map[string]string),
		shutdownNotify: make(chan struct{}), openingFiles: make(map[string]*sync.Mutex),
		pendingSessionNames: make(map[string]struct{}), inputPauses: &SupervisorPauseTable{},
		sessionBindings:     newSessionBindingTable(),
		log:                 NewRotatingLog(DaemonLogPath(options.SocketPath, options.AgentDir)),
		daemonEventCounts:   NewDaemonEventCounts(),
		lastPublishedRoster: make(map[string]json.RawMessage),
		roster:              NewAgentRoster(),
	}
	s.sessionBindings.configPath = configPath
	for active, binding := range config.Bindings {
		copy := binding
		s.sessionBindings.byActiveID[active] = &copy
		if copy.SessionFile != nil {
			s.sessionBindings.bySessionFile[*copy.SessionFile] = &copy
		}
	}
	s.registry.bindings = s.sessionBindings
	s.passiveCatalog = &PassiveCatalog{AgentDir: options.AgentDir, IsOwned: func(path, canonicalPath string) bool { return s.registry.FindBySessionFile(path) != nil }}
	return s, nil
}

// Run binds the client socket, recovers persisted workers, accepts clients, and
// removes only the socket created by this run after the listener has closed.
func (s *Supervisor) Run(ctx context.Context) error {
	if _, err := core.RaiseOpenFileLimit(); err != nil {
		s.logLine("open file limit raise failed: " + err.Error())
	}
	if err := s.initializeTelemetry(); err != nil {
		s.logLine("daemon telemetry initialization failed: " + err.Error())
	}
	if ledger, err := s.rlmSpawnLedgerFor(nil); err == nil {
		go func() { _, _, _ = ledger.Read() }()
	}
	s.mu.Lock()
	if s.listener != nil || s.closed {
		s.mu.Unlock()
		return fmt.Errorf("supervisor already running or closed")
	}
	parent := filepath.Dir(s.options.SocketPath)
	if parent == SocketDir() {
		if err := EnsureDir(parent); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("prepare supervisor socket directory: %w", err)
		}
	} else if err := os.MkdirAll(parent, 0o700); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("prepare supervisor socket directory: %w", err)
	}
	if err := prepareSupervisorSocketPath(s.options.SocketPath); err != nil {
		s.mu.Unlock()
		return err
	}
	listener, err := types.BindTransport(s.options.SocketPath)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("bind supervisor socket %s: %w", s.options.SocketPath, err)
	}
	if err := os.Chmod(s.options.SocketPath, 0o600); err != nil {
		listener.Close()
		os.Remove(s.options.SocketPath)
		s.mu.Unlock()
		return fmt.Errorf("restrict supervisor socket: %w", err)
	}
	s.adoptionDone = make(chan struct{})
	s.listener = listener
	identity, _ := os.Stat(s.options.SocketPath)
	s.boundSocketIdentity = identity
	s.mu.Unlock()
	journal, err := OpenTerminalCompactionJournal(filepath.Join(s.descriptorDir, "compaction-supervision.jsonl"))
	if err != nil {
		_ = listener.Close()
		if current, statErr := os.Stat(s.options.SocketPath); statErr == nil && sameFileIdentity(identity, current) {
			_ = os.Remove(s.options.SocketPath)
		}
		s.mu.Lock()
		s.listener = nil
		s.closed = true
		s.mu.Unlock()
		return fmt.Errorf("open compaction supervision journal: %w", err)
	}
	s.compactionJournal = journal
	s.logLine(fmt.Sprintf("supervisor started pid %d", os.Getpid()))
	defer func() {
		_ = listener.Close()
		if err := journal.Close(); err != nil {
			s.logLine(fmt.Sprintf("close terminal compaction journal: %v", err))
		}
		if current, err := os.Stat(s.options.SocketPath); err == nil && sameFileIdentity(identity, current) {
			_ = os.Remove(s.options.SocketPath)
		}
		s.flushTelemetryOnExit(context.Background())
		s.mu.Lock()
		s.listener = nil
		s.closed = true
		s.mu.Unlock()
	}()
	acceptCtx, cancelAccept := context.WithCancel(ctx)
	defer cancelAccept()
	go func() {
		select {
		case <-acceptCtx.Done():
		case <-s.shutdownNotify:
			cancelAccept()
		}
		_ = listener.Close()
	}()
	// Recovery runs concurrently with accept: adopted workers must be able to
	// self-register while the descriptor scan is still in progress.
	adopted := s.adoptionDone
	go func() {
		defer close(adopted)
		s.adoptionErr = s.AdoptPersistedWorkers(ctx)
		if s.adoptionErr != nil {
			slogDaemonError("adopt persisted workers", s.adoptionErr)
		}
	}()
	go s.InstallSignalDrain(ctx)
	go ReapPredecessorWorkers(ctx, s.options.SocketPath, map[uint32]struct{}{})
	go runPostAdoptionTasks(ctx, adopted, s.ReportDormantScheduledJobs, s.SpawnPassiveCatalogWarmup)
	return ServeAcceptLoop(acceptCtx, listener, func(conn net.Conn) {
		if err := s.ServeClientConnection(acceptCtx, conn); err != nil && acceptCtx.Err() == nil {
			s.logLine("client connection failed: " + err.Error())
		}
	})
}

func runPostAdoptionTasks(ctx context.Context, adopted <-chan struct{}, report, warmup func(context.Context)) {
	select {
	case <-ctx.Done():
		return
	case <-adopted:
	}
	if ctx.Err() != nil {
		return
	}
	go report(ctx)
	warmup(ctx)
}

func prepareSupervisorSocketPath(path string) error {
	metadata, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat supervisor socket path: %w", err)
	}
	if metadata.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("daemon socket path exists and is not a socket: %s", path)
	}
	if conn, dialErr := connectSocketWithin(path, 250*time.Millisecond); dialErr == nil {
		conn.Close()
		return fmt.Errorf("daemon socket already in use: %s", path)
	} else if !os.IsNotExist(dialErr) && !errors.Is(dialErr, syscall.ECONNREFUSED) {
		return fmt.Errorf("could not verify daemon socket is stale: %w", dialErr)
	}
	current, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recheck supervisor socket path: %w", err)
	}
	if !os.SameFile(metadata, current) {
		return fmt.Errorf("daemon socket changed ownership while preparing: %s", path)
	}
	if conn, dialErr := connectSocketWithin(path, 250*time.Millisecond); dialErr == nil {
		conn.Close()
		return fmt.Errorf("daemon socket already in use: %s", path)
	} else if !os.IsNotExist(dialErr) && !errors.Is(dialErr, syscall.ECONNREFUSED) {
		return fmt.Errorf("could not verify daemon socket is stale: %w", dialErr)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale supervisor socket: %w", err)
	}
	return nil
}

func sameFileIdentity(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b)
}

func slogDaemonError(operation string, err error) {
	slog.Error(operation, "error", err)
}

// RunSupervisor is the daemon process entry point.
func RunSupervisor(ctx context.Context, options SupervisorOptions) error {
	supervisor, err := NewSupervisor(options)
	if err != nil {
		return err
	}
	return supervisor.Run(ctx)
}
