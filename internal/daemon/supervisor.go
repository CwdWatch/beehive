package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// Supervisor owns the daemon client socket and its accepting lifecycle.
type Supervisor struct {
	options  SupervisorOptions
	mu       sync.Mutex
	listener net.Listener
	closed   bool
}

// NewSupervisor prepares the daemon's descriptor directory and binds its configured socket.
func NewSupervisor(options SupervisorOptions) (*Supervisor, error) {
	if err := os.MkdirAll(filepath.Dir(options.SocketPath), 0o700); err != nil {
		return nil, fmt.Errorf("create supervisor socket directory: %w", err)
	}
	if err := os.MkdirAll(options.AgentDir, 0o700); err != nil {
		return nil, fmt.Errorf("create agent directory: %w", err)
	}
	return &Supervisor{options: options}, nil
}

// Run binds the supervisor socket and serves JSONL command connections until cancellation.
func (s *Supervisor) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.listener != nil || s.closed {
		s.mu.Unlock()
		return fmt.Errorf("supervisor already running or closed")
	}
	if err := os.Remove(s.options.SocketPath); err != nil && !os.IsNotExist(err) {
		s.mu.Unlock()
		return fmt.Errorf("remove stale supervisor socket: %w", err)
	}
	listener, err := net.Listen("unix", s.options.SocketPath)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("bind supervisor socket: %w", err)
	}
	s.listener = listener
	s.mu.Unlock()
	defer func() {
		listener.Close()
		os.Remove(s.options.SocketPath)
		s.mu.Lock()
		s.listener = nil
		s.closed = true
		s.mu.Unlock()
	}()
	go func() { <-ctx.Done(); listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept supervisor client: %w", err)
		}
		go s.serveConnection(ctx, conn)
	}
}

func (s *Supervisor) serveConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	writer := bufio.NewWriter(conn)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		var envelope struct {
			ID      string          `json:"id"`
			Command json.RawMessage `json:"command"`
		}
		if json.Unmarshal(scanner.Bytes(), &envelope) != nil {
			continue
		}
		reply, _ := json.Marshal(map[string]any{"type": "response", "id": envelope.ID, "ok": false, "error": "unsupported command"})
		if _, err := writer.Write(append(reply, '\n')); err != nil {
			return
		}
		if err := writer.Flush(); err != nil {
			return
		}
	}
}
