package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const UnknownSessionWorkerPrefix = "Unknown session worker"
const registrationBaseBackoff = 250 * time.Millisecond
const registrationMaxBackoff = 30 * time.Second
const registrationConnectTimeout = time.Second
const registrationResponseTimeout = 10 * time.Second

// RegistrationSignal is a state change that requires a worker to re-register.
type RegistrationSignal struct{ SessionID string }

// RegistrationHandle lets the worker publish its persisted ID and observe terminal refusal.
type RegistrationHandle struct {
	mu        sync.Mutex
	sessionID *string
	signals   chan RegistrationSignal
	retired   chan struct{}
	once      sync.Once
	cancel    context.CancelFunc
}

// NotifySessionCreated records the durable session ID and requests an in-place registration update.
func (h *RegistrationHandle) NotifySessionCreated(sessionID string) {
	h.mu.Lock()
	h.sessionID = &sessionID
	h.mu.Unlock()
	select {
	case h.signals <- RegistrationSignal{SessionID: sessionID}:
	default:
	}
}

// Retired blocks until the supervisor definitively rejects this worker identity.
func (h *RegistrationHandle) Retired() <-chan struct{} { return h.retired }

func (h *RegistrationHandle) stop() {
	if h != nil && h.cancel != nil {
		h.cancel()
	}
}
func (h *RegistrationHandle) currentSessionID() *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessionID == nil {
		return nil
	}
	s := *h.sessionID
	return &s
}

// StartRegistration starts the supervisor registration and liveness loop, or returns nil without a supervisor.
func StartRegistration(config WorkerConfig) *RegistrationHandle {
	if config.SupervisorSocketPath == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &RegistrationHandle{signals: make(chan RegistrationSignal, 1), retired: make(chan struct{}), cancel: cancel}
	go (&registrationTask{config: config, handle: h}).run(ctx)
	return h
}

type registrationTask struct {
	config WorkerConfig
	handle *RegistrationHandle
}

func (t *registrationTask) run(ctx context.Context) {
	backoff := registrationBaseBackoff
	for {
		reader, conn, err := t.connectAndRegister(ctx)
		if err == nil {
			backoff = registrationBaseBackoff
			err = t.hold(ctx, reader, conn)
			_ = conn.Close()
		}
		if err != nil && isDefinitiveRegistrationRejection(err.Error()) {
			t.handle.once.Do(func() { close(t.handle.retired) })
			return
		}
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
		backoff *= 2
		if backoff > registrationMaxBackoff {
			backoff = registrationMaxBackoff
		}
	}
}
func (t *registrationTask) connectAndRegister(ctx context.Context) (*bufio.Reader, net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, registrationConnectTimeout)
	conn, err := types.ConnectTransport(dialCtx, t.config.SupervisorSocketPath)
	cancel()
	if err != nil {
		return nil, nil, fmt.Errorf("registration connect: %w", err)
	}
	reader := bufio.NewReader(conn)
	hello, err := readRegistrationLine(reader)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("read daemon hello: %w", err)
	}
	var first map[string]any
	if json.Unmarshal(hello, &first) != nil || first["type"] != "daemon_hello" {
		conn.Close()
		return nil, nil, errors.New("unexpected first line from supervisor")
	}
	if err = t.sendRegister(func() ([]byte, error) { return readRegistrationLine(reader) }, conn, t.handle.currentSessionID()); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return reader, conn, nil
}
func (t *registrationTask) sendRegister(nextLine func() ([]byte, error), conn net.Conn, sessionID *string) error {
	id := NewDisplayID()
	command := map[string]any{"type": "worker_register", "activeSessionId": t.config.ActiveSessionID, "socketPath": t.config.SocketPath, "workerInstanceId": t.config.WorkerInstanceID, "token": t.config.Token, "pid": os.Getpid()}
	if sessionID != nil {
		command["sessionId"] = *sessionID
	}
	request := map[string]any{"type": "command", "id": id, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": command}
	line, err := json.Marshal(request)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err = conn.Write(line); err != nil {
		return fmt.Errorf("write registration: %w", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(registrationResponseTimeout))
	defer conn.SetReadDeadline(time.Time{})
	for {
		raw, err := nextLine()
		if err != nil {
			return err
		}
		var response map[string]any
		if json.Unmarshal(raw, &response) != nil {
			return errors.New("invalid supervisor response")
		}
		responseID, _ := response["id"].(string)
		if responseID != id {
			continue
		}
		success, _ := response["success"].(bool)
		if !success {
			message, _ := response["error"].(string)
			if message == "" {
				message = "unknown error"
			}
			return fmt.Errorf("registration rejected: %s", message)
		}
		return nil
	}
}
func (t *registrationTask) hold(ctx context.Context, reader *bufio.Reader, conn net.Conn) error {
	type lineResult struct {
		line []byte
		err  error
	}
	lines := make(chan lineResult, 1)
	go func() {
		for {
			line, err := readRegistrationLine(reader)
			select {
			case lines <- lineResult{line, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	next := func() ([]byte, error) { result := <-lines; return result.line, result.err }
	for {
		select {
		case result := <-lines:
			if result.err == nil {
				continue
			}
			if result.err == io.EOF {
				return errors.New("supervisor closed the registration connection")
			}
			return fmt.Errorf("registration connection error: %w", result.err)
		case signal := <-t.handle.signals:
			id := signal.SessionID
			t.handle.mu.Lock()
			t.handle.sessionID = &id
			t.handle.mu.Unlock()
			if err := t.sendRegister(next, conn, &id); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}
func readRegistrationLine(reader *bufio.Reader) ([]byte, error) {
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		return nil, errors.New("empty line from supervisor")
	}
	return line, nil
}
func isDefinitiveRegistrationRejection(message string) bool {
	return strings.Contains(message, UnknownSessionWorkerPrefix)
}

// TombstonedRegistrationRefusal formats the terminal refusal sent for a stopping worker.
func TombstonedRegistrationRefusal(activeSessionID string) string {
	return fmt.Sprintf("%s: %s is stopping: the stop was forwarded; registration refused", UnknownSessionWorkerPrefix, activeSessionID)
}
