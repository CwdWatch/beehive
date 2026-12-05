package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	acceptExit                 atomic.Bool
	shutdownNotify             chan struct{}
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
	return ServeAcceptLoop(acceptCtx, listener, func(conn net.Conn) {
		go s.serveConnection(acceptCtx, conn)
	})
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
	if conn, dialErr := net.DialTimeout("unix", path, 250*time.Millisecond); dialErr == nil {
		conn.Close()
		return fmt.Errorf("daemon socket already in use: %s", path)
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
	if conn, dialErr := net.DialTimeout("unix", path, 250*time.Millisecond); dialErr == nil {
		conn.Close()
		return fmt.Errorf("daemon socket already in use: %s", path)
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

func (s *Supervisor) serveConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	connectionID := NewDisplayID()
	s.mu.Lock()
	s.clientConnections[connectionID] = connectionID
	s.mu.Unlock()
	attached := NewClientSubscriptions(connectionID, 64)
	defer func() {
		for _, sessionID := range attached.SessionIDs() {
			attached.Detach(s.subscribers, sessionID)
		}
		s.mu.Lock()
		delete(s.clientConnections, connectionID)
		s.mu.Unlock()
	}()
	connectionDone := make(chan struct{})
	defer close(connectionDone)
	var writeMu sync.Mutex
	write := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeSupervisorLine(conn, value)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-connectionDone:
				return
			case event, ok := <-attached.Queue:
				if !ok {
					return
				}
				if err := write(json.RawMessage(event)); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	executable, _ := os.Executable()
	hello := map[string]any{
		"type": "daemon_hello", "socketPath": s.options.SocketPath,
		"protocol": CurrentProtocolInfo(), "schemaId": types.DaemonSchemaID,
		"schemaRevision": types.DaemonSchemaRevision, "appVersion": AppVersion(),
		"runtime":              map[string]any{"buildId": "beehive-go", "executablePath": executable},
		"supervisorGeneration": fmt.Sprintf("sup:%d", os.Getpid()),
		"supervisorPid":        os.Getpid(), "supervisorOwnerToken": NewDisplayID(),
		"supervisorSocketPath": s.options.SocketPath,
		"clientId":             connectionID, "serverCapabilities": DefaultServerCapabilities(),
	}
	if err := write(hello); err != nil {
		return
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		parsed, err := ParseDaemonCommandLine(line)
		if err != nil {
			id := SalvageID(line)
			kind := SalvageCommandType(line)
			kindValue := "unknown"
			if kind != nil && *kind != "" {
				kindValue = *kind
			}
			response := DaemonResponse{Type: kindValue, ID: id, Success: false}
			message := err.Error()
			response.Error = &message
			if write(response) != nil {
				return
			}
			continue
		}
		clientID := connectionID
		if parsed.ClientID != nil && *parsed.ClientID != "" {
			clientID = *parsed.ClientID
		}
		response := s.dispatchClientCommand(ctx, parsed, clientID, attached)
		if write(response) != nil {
			return
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		s.logLine("client read failed: " + err.Error())
	}
}

func writeSupervisorLine(conn net.Conn, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode supervisor response: %w", err)
	}
	encoded = append(encoded, '\n')
	if _, err := conn.Write(encoded); err != nil {
		return fmt.Errorf("write supervisor response: %w", err)
	}
	return nil
}

// dispatchClientCommand handles supervisor-owned commands before forwarding the
// remaining addressed commands to their resident worker.
func (s *Supervisor) dispatchClientCommand(ctx context.Context, parsed ParsedDaemonCommand, clientID string, attached *ClientSubscriptions) DaemonResponse {
	commandID, kind := parsed.ID, parsed.Type
	fail := func(message string) DaemonResponse {
		return DaemonResponse{Type: kind, ID: &commandID, Success: false, Error: &message}
	}
	if s.shuttingDown.Load() && kind != "shutdown" && kind != "worker_register" {
		return fail("Supervisor is shutting down")
	}
	switch kind {
	case "send_message":
		return s.HandleSendMessage(ctx, commandID, clientID, parsed.Command)
	case "agent_messages_status":
		lines, _ := s.HandleAgentMessagesStatusBroadcast(ctx, parsed.Command, clientID, commandID)
		var response DaemonResponse
		if len(lines) == 0 || json.Unmarshal(lines[0], &response) != nil {
			return fail("invalid agent message status response")
		}
		return response
	case "agent_messages_pause", "agent_messages_resume":
		lines, _ := s.HandleAgentMessagesPauseResumeBroadcast(ctx, parsed.Command, clientID, commandID)
		var response DaemonResponse
		if len(lines) == 0 || json.Unmarshal(lines[0], &response) != nil {
			return fail("invalid agent message response")
		}
		return response
	case "list_saved_sessions":
		command := DaemonCommand{Type: kind, Payload: parsed.Command}
		return s.HandleSavedSessionList(commandID, command, func(map[string]any) bool { return true })
	case "roster_subscribe":
		return s.HandleRosterSubscribe(commandID, kind)
	case "roster_unsubscribe":
		return s.HandleRosterUnsubscribe(commandID, kind)
	case "list":
		var request struct {
			All        *bool   `json:"all"`
			CWD        *string `json:"cwd"`
			SessionDir *string `json:"sessionDir"`
		}
		if err := json.Unmarshal(parsed.Command, &request); err != nil {
			return fail("invalid list command: " + err.Error())
		}
		return s.HandleList(ctx, commandID, kind, request.All, request.CWD, request.SessionDir)
	case "worker_register":
		var request struct {
			ActiveSessionID  string  `json:"activeSessionId"`
			SessionID        *string `json:"sessionId"`
			SocketPath       string  `json:"socketPath"`
			WorkerInstanceID *string `json:"workerInstanceId"`
			PID              int     `json:"pid"`
			Token            string  `json:"token"`
		}
		if err := json.Unmarshal(parsed.Command, &request); err != nil {
			return fail("invalid worker registration: " + err.Error())
		}
		registration := WorkerRegistration{ActiveSessionID: request.ActiveSessionID, SessionID: request.SessionID, SocketPath: request.SocketPath, WorkerInstanceID: request.WorkerInstanceID, PID: request.PID}
		return s.HandleWorkerRegister(ctx, commandID, kind, registration, request.Token)
	case "worker_roster_delta":
		var delta WorkerRosterDelta
		if err := json.Unmarshal(parsed.Command, &delta); err != nil {
			return fail("invalid roster delta: " + err.Error())
		}
		return s.HandleWorkerRosterDelta(ctx, commandID, kind, delta)
	}
	selector, present := ClientActiveSessionSelector(parsed.Command)
	if !present {
		return fail("Supervisor cannot route daemon command: " + kind)
	}
	resident, err := s.registry.Resolve(selector)
	if err != nil {
		wake := s.WakeSavedSession(ctx, selector)
		if wake.Woken == nil {
			return fail(wake.Fallthrough)
		}
		resident = wake.Woken
	}
	commandType, payload, err := ClientCommandPayload(parsed.Command, clientID)
	if err != nil {
		return fail(err.Error())
	}
	response, err := s.routeCommandTyped(ctx, resident, commandType, payload, time.Duration(ClientRouteTimeout(DaemonCommand{Type: commandType, Payload: payload}))*time.Millisecond, ClientRequest)
	if err != nil {
		return fail(err.Error())
	}
	response.ID = &commandID
	if response.Success {
		switch kind {
		case "attach", "reattach":
			attached.Attach(s.subscribers, resident.WorkerID)
		case "detach":
			attached.Detach(s.subscribers, selector)
		}
	}
	return response
}

// RunSupervisor is the daemon process entry point.
func RunSupervisor(ctx context.Context, options SupervisorOptions) error {
	supervisor, err := NewSupervisor(options)
	if err != nil {
		return err
	}
	return supervisor.Run(ctx)
}
