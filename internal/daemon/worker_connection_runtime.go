package daemon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

type workerConnectionRole uint8

const (
	workerUnauthenticated workerConnectionRole = iota
	workerSupervisor
	workerSessionClient
	workerPeer
)

type workerConnection struct {
	worker     *Worker
	conn       net.Conn
	writeMu    sync.Mutex
	sink       *ConnectionSink
	token      string
	roleMu     sync.Mutex
	role       workerConnectionRole
	claim      bool
	grant      PeerGrant
	attached   bool
	generation string
	closed     chan struct{}
	closeOnce  sync.Once
}

// ServeConnections binds the worker socket and serves accepted connections.
// Context cancellation or a successful shutdown closes the listener; accepted
// connections remain alive until their peers disconnect or the process exits.
func (w *Worker) ServeConnections(ctx context.Context) error {
	w.connectionLifecycleMu.Lock()
	if w.connectionClosing {
		w.connectionLifecycleMu.Unlock()
		return nil
	}
	if err := PrepareSocketPath(w.Config.SocketPath); err != nil {
		w.connectionLifecycleMu.Unlock()
		return err
	}
	listener, err := types.BindTransport(w.Config.SocketPath)
	if err != nil {
		w.connectionLifecycleMu.Unlock()
		_ = w.closeRecoveryJournal()
		return fmt.Errorf("bind worker socket %s: %w", w.Config.SocketPath, err)
	}
	w.connectionListenerClose = listener.Close
	w.connectionServeClosed = make(chan struct{})
	w.connectionLifecycleMu.Unlock()
	socketIdentity, err := os.Lstat(w.Config.SocketPath)
	if err != nil {
		_ = listener.Close()
		return err
	}
	defer func() {
		_ = listener.Close()
		CleanupSocketPath(w.Config.SocketPath, socketIdentity)
		w.connectionLifecycleMu.Lock()
		closing := w.connectionClosing
		closed := w.connectionServeClosed
		w.connectionListenerClose = nil
		w.connectionLifecycleMu.Unlock()
		if !closing {
			if err := w.closeRecoveryJournal(); err != nil {
				slogDaemonError("close worker recovery journal", err)
			}
		}
		close(closed)
	}()
	RestrictSocketPath(w.Config.SocketPath)
	if w.Snapshot().Created {
		w.recoveryMu.Lock()
		w.recoveryJournalReady = true
		_, recoveryErr := w.recoveryJournalLocked()
		w.recoveryMu.Unlock()
		if recoveryErr != nil {
			return fmt.Errorf("open worker recovery journal: %w", recoveryErr)
		}
	}
	if w.Config.SupervisorSocketPath != "" {
		StartSupervisorMonitor(w)
	}
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			w.connectionLifecycleMu.Lock()
			closing := w.connectionClosing
			w.connectionLifecycleMu.Unlock()
			if closing {
				return nil
			}
			return fmt.Errorf("worker accept: %w", err)
		}
		go func() {
			if err := w.HandleWorkerConnection(ctx, conn); err != nil {
				slogDaemonError("worker connection", err)
			}
		}()
	}
}

// HandleWorkerConnection serves one authenticated worker-protocol connection.
func (w *Worker) HandleWorkerConnection(ctx context.Context, conn net.Conn) error {
	defer conn.Close()
	token := NewDisplayID()
	events, entrySeq, unsubscribe := w.Events.SubscribeFrom()
	defer unsubscribe()
	sink := NewConnectionSink(entrySeq)
	if !w.RegisterConnection(token, sink) {
		return fmt.Errorf("worker connection registration refused")
	}
	defer func() {
		w.ReleaseConnection(token)
		select {
		case w.Work <- struct{}{}:
		default:
		}
	}()
	c := &workerConnection{worker: w, conn: conn, sink: sink, token: token, role: workerUnauthenticated, closed: make(chan struct{})}
	hello, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "daemon_hello"})
	data, err := json.Marshal(map[string]any{"type": "daemon_hello", "socketPath": w.Config.SocketPath, "protocol": CurrentProtocolInfo(), "schemaId": "beehive.daemon", "schemaRevision": 7, "appVersion": AppVersion(), "runtime": nil, "supervisorGeneration": nil, "supervisorPid": os.Getpid(), "supervisorOwnerToken": nil, "supervisorProcessStartId": nil, "supervisorSocketPath": nil, "clientId": NewDisplayID(), "serverCapabilities": workerServerCapabilities(w.Config.AgentDir)})
	if err != nil {
		return err
	}
	if err := c.writeFrame(hello, data); err != nil {
		return fmt.Errorf("write worker hello: %w", err)
	}
	go c.fanout(events)
	defer c.close()
	for {
		frame, err := readWorkerFrame(conn)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		var header struct {
			CommandType string `json:"commandType"`
			RequestID   string `json:"requestId"`
		}
		if err := json.Unmarshal(frame.Header, &header); err != nil {
			return fmt.Errorf("invalid worker frame header: %w", err)
		}
		var decodedPayload any
		if err := json.Unmarshal(frame.Payload, &decodedPayload); err != nil {
			return fmt.Errorf("invalid worker command JSON for %s: %w", header.CommandType, err)
		}
		role := c.getRole()
		if role == workerUnauthenticated {
			if header.CommandType == "peer_auth" {
				grant, authErr := w.AuthenticatePeerPayload(frame.Payload)
				if authErr != nil {
					c.writeFailure(header.RequestID, "peer_auth", authErr.Error())
					return nil
				}
				if grant.Purpose == PeerPurposeWorker {
					c.setRole(workerPeer)
				} else {
					c.setRole(workerSessionClient)
				}
				c.grant = grant
				c.writeSuccess(header.RequestID, "peer_auth", peerAuthSuccessData(grant))
				continue
			}
			if header.CommandType != "worker_auth" || AuthenticateWorkerPayload(w.Config, frame.Payload) != nil {
				c.writeFailure(header.RequestID, "worker_auth", "Worker authentication failed")
				return nil
			}
			var auth struct {
				Generation string `json:"supervisorGeneration"`
			}
			_ = json.Unmarshal(frame.Payload, &auth)
			c.setRole(workerSupervisor)
			c.roleMu.Lock()
			c.claim = true
			c.roleMu.Unlock()
			c.generation = auth.Generation
			w.supervisorClaims.Add(1)
			c.writeSuccess(header.RequestID, "worker_auth", map[string]any{"capabilities": workerAuthCapabilities(w.Config)})
			continue
		}
		if role == workerSessionClient && !peerCommandAllowed(header.CommandType, frame.Payload, c.grant) {
			c.writeFailure(header.RequestID, header.CommandType, PeerCommandNotAllowed)
			continue
		}
		if role == workerPeer && !workerPeerCommandAllowed(header.CommandType, frame.Payload, c.grant) {
			c.writeFailure(header.RequestID, header.CommandType, PeerCommandNotAllowed)
			continue
		}
		requestID, command := header.RequestID, header.CommandType
		payloadRaw := append(json.RawMessage(nil), frame.Payload...)
		if role == workerSupervisor && command == "worker_register_peer_transport" {
			grant, err := parsePeerGrantRegistration(payloadRaw)
			if err != nil {
				c.writeFailure(requestID, command, err.Error())
			} else if err := w.RegisterPeerGrant(grant, c.generation); err != nil {
				c.writeFailure(requestID, command, err.Error())
			} else {
				c.writeSuccess(requestID, command, nil)
			}
			continue
		}
		if role == workerSessionClient && (command == "attach" || command == "detach") {
			var fields map[string]json.RawMessage
			if json.Unmarshal(payloadRaw, &fields) == nil {
				fields["connectionToken"], _ = json.Marshal(token)
				payloadRaw, _ = json.Marshal(fields)
			}
		}
		if role == workerSupervisor && command == "shutdown" {
			response := w.DispatchCommand(ctx, command, payloadRaw)
			c.writeResponse(requestID, response)
			if response.Success {
				if err := w.closeWorkerListener(ctx); err != nil {
					slogDaemonError("worker listener shutdown", err)
				}
				os.Exit(0)
			}
			continue
		}
		go func() {
			response := w.DispatchCommand(ctx, command, payloadRaw)
			if role == workerSupervisor && command == "create" && response.Success {
				w.recoveryMu.Lock()
				w.recoveryJournalReady = true
				_, err := w.recoveryJournalLocked()
				w.recoveryMu.Unlock()
				if err != nil {
					response = responseFailure(&requestID, command, err.Error(), nil)
				}
			}
			if role == workerSessionClient && response.Success {
				switch command {
				case "attach":
					c.setAttached(true)
				case "detach":
					c.setAttached(false)
				}
			}
			c.writeResponse(requestID, response)
		}()
	}
}

func readWorkerFrame(r io.Reader) (PrivateFrame, error) {
	prefix := make([]byte, FramePrefixBytes)
	if _, err := io.ReadFull(r, prefix); err != nil {
		return PrivateFrame{}, err
	}
	h, p := binary.BigEndian.Uint32(prefix), binary.BigEndian.Uint32(prefix[4:])
	if h == 0 || int(h) > DefaultPrivateFrameLimits.MaxHeaderBytes || uint64(p) > uint64(DefaultPrivateFrameLimits.MaxPayloadBytes) {
		return PrivateFrame{}, fmt.Errorf("invalid private frame length")
	}
	header, payload := make([]byte, int(h)), make([]byte, int(p))
	if _, err := io.ReadFull(r, header); err != nil {
		return PrivateFrame{}, err
	}
	if _, err := io.ReadFull(r, payload); err != nil {
		return PrivateFrame{}, err
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(header, &object) != nil || object == nil {
		return PrivateFrame{}, fmt.Errorf("invalid private frame routing header")
	}
	return PrivateFrame{Header: header, Payload: payload}, nil
}

func (w *Worker) closeWorkerListener(_ context.Context) error {
	w.connectionLifecycleMu.Lock()
	w.connectionClosing = true
	closeListener := w.connectionListenerClose
	closed := w.connectionServeClosed
	if closeListener == nil {
		w.connectionLifecycleMu.Unlock()
		return nil
	}
	w.connectionLifecycleMu.Unlock()
	err := closeListener()
	<-closed
	if err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

func (c *workerConnection) setAttached(attached bool) {
	c.roleMu.Lock()
	c.attached = attached
	c.roleMu.Unlock()
}
func (c *workerConnection) streamsEvents() bool {
	c.roleMu.Lock()
	defer c.roleMu.Unlock()
	return c.role == workerSupervisor || c.role == workerSessionClient && c.attached
}

func (c *workerConnection) close() {
	c.closeOnce.Do(func() {
		c.roleMu.Lock()
		claimed := c.claim
		c.roleMu.Unlock()
		if claimed {
			c.worker.supervisorClaims.Add(-1)
		}
		close(c.closed)
		c.sink.MarkClosed()
		_ = c.conn.Close()
	})
}
func (c *workerConnection) writeFrame(header, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return types.WriteFrame(c.conn, header, payload, DefaultPrivateFrameLimits)
}
func (c *workerConnection) fanout(events <-chan OutboundFrame) {
	for {
		select {
		case <-c.closed:
			return
		case frame, ok := <-events:
			if !ok {
				c.sink.MarkClosed()
				return
			}
			if c.streamsEvents() {
				var payload map[string]json.RawMessage
				_ = json.Unmarshal(frame.Payload, &payload)
				var active any
				_ = json.Unmarshal(payload["activeSessionId"], &active)
				header, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": frame.OutboundType, "activeSessionId": active})
				if err := c.writeFrame(header, frame.Payload); err != nil {
					c.sink.MarkClosed()
					c.close()
					return
				}
			}
			c.sink.MarkFlushed(frame.Seq)
		}
	}
}
func (c *workerConnection) writeFailure(id, command, message string) {
	response := responseFailure(&id, command, message, nil)
	c.writeResponse(id, response)
}
func (c *workerConnection) writeSuccess(id, command string, data any) {
	response := responseSuccess(&id, command, data)
	c.writeResponse(id, response)
}

type workerPrivateResponse struct {
	ID      *string `json:"id,omitempty"`
	Command string  `json:"command"`
	Success bool    `json:"success"`
	Data    any     `json:"data,omitempty"`
	Error   *string `json:"error,omitempty"`
}

func (c *workerConnection) writeResponse(id string, response DaemonResponse) {
	c.sink.WaitFlushed(c.worker.Events.CurrentSeq())
	headerFields := map[string]any{"kind": "outbound", "requestId": id, "outboundType": "response"}
	if response.Type == "attach" || response.Type == "reattach" {
		headerFields["ok"] = response.Success
		if data, ok := response.Data.(map[string]any); ok {
			if activeSessionID, ok := data["activeSessionId"].(string); ok {
				headerFields["activeSessionId"] = activeSessionID
			}
		}
	}
	header, _ := json.Marshal(headerFields)
	payload, err := json.Marshal(workerPrivateResponse{
		ID: response.ID, Command: response.Type, Success: response.Success,
		Data: response.Data, Error: response.Error,
	})
	if err != nil {
		payload = []byte(`{}`)
	}
	if err := c.writeFrame(header, payload); err != nil {
		slogDaemonError("worker response write", err)
	}
}

func payloadTargetsSession(payload []byte, activeSessionID string) bool {
	var fields struct {
		ActiveSessionID string `json:"activeSessionId"`
	}
	return json.Unmarshal(payload, &fields) == nil && fields.ActiveSessionID == activeSessionID
}

func workerAuthCapabilities(config WorkerConfig) []string {
	capabilities := []string{"agent_roster"}
	if config.WorkerInstanceID != "" {
		capabilities = append(capabilities, "direct_peer_transport")
	}
	return capabilities
}
