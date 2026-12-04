package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// Supervisor is the daemon process coordinator. Its durable state is kept under
// descriptorDir; workers and clients are supervised for the lifetime of Run.
type Supervisor struct {
	options               SupervisorOptions
	descriptorDir         string
	mu                    sync.Mutex
	listener              net.Listener
	closed                bool
	registry              *SessionRegistry
	events                chan json.RawMessage
	subscribers           *SessionSubscribers
	clientConnections     map[string]string
	shuttingDown          atomic.Bool
	shutdownStarted       atomic.Bool
	acceptExit            atomic.Bool
	shutdownNotify        chan struct{}
	openingFiles          map[string]*sync.Mutex
	pendingSessionNames   map[string]struct{}
	inputPauses           *SupervisorPauseTable
	boundSocketIdentity   os.FileInfo
	sessionBindings       *sessionBindingTable
	log                   *RotatingLog
	telemMu               sync.Mutex
	telem                 *TelemetryClient
	daemonEventCountsMu   sync.Mutex
	daemonEventCounts     *DaemonEventCounts
	rlmLedgerMu           sync.Mutex
	rlmLedger             *RLMChildLedger
	lastPublishedRosterMu sync.Mutex
	lastPublishedRoster   map[string]json.RawMessage
	compactionJournal     *TerminalCompactionJournal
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
	config := struct {
		Version           int     `json:"version"`
		SocketPath        string  `json:"socketPath"`
		DefaultSessionDir *string `json:"defaultSessionDir"`
	}{Version: 1, SocketPath: options.SocketPath}
	sessionsDir, err := SessionsDir(options.AgentDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sessions directory: %w", err)
	}
	config.DefaultSessionDir = &sessionsDir
	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode supervisor config: %w", err)
	}
	if err := os.WriteFile(filepath.Join(descriptorDir, "supervisor-config"), encoded, 0o600); err != nil {
		return nil, fmt.Errorf("persist supervisor config: %w", err)
	}
	return &Supervisor{
		options: options, descriptorDir: descriptorDir,
		registry: NewSessionRegistry(), events: make(chan json.RawMessage, 256),
		subscribers: NewSessionSubscribers(), clientConnections: make(map[string]string),
		shutdownNotify: make(chan struct{}), openingFiles: make(map[string]*sync.Mutex),
		pendingSessionNames: make(map[string]struct{}), inputPauses: &SupervisorPauseTable{},
		sessionBindings:     newSessionBindingTable(),
		log:                 NewRotatingLog(DaemonLogPath(options.SocketPath, options.AgentDir)),
		daemonEventCounts:   NewDaemonEventCounts(),
		lastPublishedRoster: make(map[string]json.RawMessage),
	}, nil
}

// Run binds the client socket, recovers persisted workers, accepts clients, and
// removes only the socket created by this run after the listener has closed.
func (s *Supervisor) Run(ctx context.Context) error {
	if err := s.RaiseOpenFileLimit(); err != nil {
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
	if err := os.MkdirAll(filepath.Dir(s.options.SocketPath), 0o700); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("prepare supervisor socket directory: %w", err)
	}
	if err := os.Remove(s.options.SocketPath); err != nil && !os.IsNotExist(err) {
		s.mu.Unlock()
		return fmt.Errorf("remove stale supervisor socket: %w", err)
	}
	listener, err := net.Listen("unix", s.options.SocketPath)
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
		if current, err := os.Stat(s.options.SocketPath); err == nil && sameFileIdentity(identity, current) {
			_ = os.Remove(s.options.SocketPath)
		}
		s.flushTelemetryOnExit(context.Background())
		s.mu.Lock()
		s.listener = nil
		s.closed = true
		s.mu.Unlock()
	}()
	go func() {
		select {
		case <-ctx.Done():
			_ = listener.Close()
		case <-s.shutdownNotify:
			_ = listener.Close()
		}
	}()
	// Recovery runs concurrently with accept: adopted workers must be able to
	// self-register while the descriptor scan is still in progress.
	adopted := make(chan struct{})
	go func() {
		defer close(adopted)
		if err := s.AdoptPersistedWorkers(ctx); err != nil {
			slogDaemonError("adopt persisted workers", err)
		}
	}()
	go s.InstallSignalDrain(ctx)
	go ReapPredecessorWorkers(ctx, s.options.SocketPath, map[uint32]struct{}{})
	go func() {
		<-adopted
		s.ReportDormantScheduledJobs(ctx)
		s.SpawnPassiveCatalogWarmup(ctx)
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || s.acceptExit.Load() {
				return nil
			}
			return fmt.Errorf("accept supervisor client: %w", err)
		}
		go s.serveConnection(ctx, conn)
	}
}

func sameFileIdentity(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b)
}

func (s *Supervisor) serveConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	// The protocol handler owns framing, typed command parsing and response
	// serialization; keep one connection isolated from accept-loop failures.
	if err := s.ServeClientConnection(ctx, conn); err != nil && ctx.Err() == nil {
		slogDaemonError("supervisor client connection", err)
	}
}

// RunSupervisor is the daemon process entry point.
func RunSupervisor(ctx context.Context, options SupervisorOptions) error {
	supervisor, err := NewSupervisor(options)
	if err != nil {
		return err
	}
	return supervisor.Run(ctx)
}
