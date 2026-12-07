package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type LinkTimeout struct{}

func (LinkTimeout) Error() string { return "supervisor link request timed out" }

type LinkWriteFailed struct{ Err error }

func (e LinkWriteFailed) Error() string {
	return "supervisor link write failed before the request was sent"
}
func (e LinkWriteFailed) Unwrap() error { return e.Err }

type DaemonResponse struct {
	Type      string  `json:"type"`
	ID        *string `json:"id,omitempty"`
	Success   bool    `json:"success"`
	Data      any     `json:"data,omitempty"`
	dataRaw   json.RawMessage
	Error     *string                `json:"error,omitempty"`
	ErrorInfo *types.DaemonErrorInfo `json:"errorInfo,omitempty"`
}

// decodeWorkerResponse maps the private command field to the internal response name.
func decodeWorkerResponse(payload []byte) (DaemonResponse, error) {
	var wire struct {
		DaemonResponse
		Command *string `json:"command"`
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&wire); err != nil {
		return DaemonResponse{}, err
	}
	if len(bytes.TrimSpace(payload[decoder.InputOffset():])) != 0 {
		return DaemonResponse{}, errors.New("trailing data")
	}
	if wire.Command != nil {
		wire.Type = *wire.Command
	}
	return wire.DaemonResponse, nil
}

type SupervisorLink struct{ socketPath string }

func NewSupervisorLink(socketPath string) *SupervisorLink {
	return &SupervisorLink{socketPath: socketPath}
}
func (s *SupervisorLink) SocketPath() string { return s.socketPath }

type linkClient struct {
	conn   net.Conn
	reader *bufio.Reader
	nextID uint64
}

func (s *SupervisorLink) connect(ctx context.Context) (*linkClient, error) {
	conn, err := types.ConnectTransport(ctx, s.socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect supervisor %s: %w", s.socketPath, err)
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	c := &linkClient{conn: conn, reader: bufio.NewReader(conn)}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read supervisor hello: %w", err)
	}
	var hello map[string]any
	if err = json.Unmarshal(line, &hello); err != nil {
		conn.Close()
		return nil, fmt.Errorf("invalid supervisor hello: %s: %w", line, err)
	}
	if hello["type"] != "daemon_hello" {
		conn.Close()
		return nil, errors.New("supervisor link handshake failed")
	}
	return c, nil
}
func (c *linkClient) request(ctx context.Context, command any) (DaemonResponse, error) {
	if err := ctx.Err(); err != nil {
		return DaemonResponse{}, err
	}
	c.nextID++
	id := fmt.Sprintf("link-%d", c.nextID)
	envelope := map[string]any{"type": "command", "id": id, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": command}
	line, err := json.Marshal(envelope)
	if err != nil {
		return DaemonResponse{}, fmt.Errorf("serialize link command: %w", err)
	}
	line = append(line, '\n')
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(deadline)
	}
	if _, err = c.conn.Write(line); err != nil {
		return DaemonResponse{}, LinkWriteFailed{err}
	}
	for {
		raw, err := c.reader.ReadBytes('\n')
		if err != nil {
			var netErr net.Error
			if ctx.Err() != nil || (errors.As(err, &netErr) && netErr.Timeout()) {
				return DaemonResponse{}, LinkTimeout{}
			}
			return DaemonResponse{}, fmt.Errorf("supervisor link closed: %w", err)
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var value map[string]json.RawMessage
		if err = json.Unmarshal(raw, &value); err != nil {
			return DaemonResponse{}, fmt.Errorf("invalid link response: %s: %w", raw, err)
		}
		var got string
		_ = json.Unmarshal(value["id"], &got)
		if got != id {
			continue
		}
		var response DaemonResponse
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err = decoder.Decode(&response); err != nil {
			return DaemonResponse{}, fmt.Errorf("invalid link response: %w", err)
		}
		response.dataRaw = value["data"]
		return response, nil
	}
}
func (s *SupervisorLink) Request(command any, timeout time.Duration) (DaemonResponse, error) {
	return s.RequestContext(context.Background(), command, timeout)
}

func (s *SupervisorLink) RequestContext(parent context.Context, command any, timeout time.Duration) (DaemonResponse, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	c, err := s.connect(ctx)
	if err != nil {
		if parent.Err() != nil {
			return DaemonResponse{}, parent.Err()
		}
		var netErr net.Error
		if ctx.Err() != nil || (errors.As(err, &netErr) && netErr.Timeout()) {
			return DaemonResponse{}, LinkTimeout{}
		}
		return DaemonResponse{}, err
	}
	defer c.conn.Close()
	response, err := c.request(ctx, command)
	if parent.Err() != nil {
		return DaemonResponse{}, parent.Err()
	}
	var writeErr LinkWriteFailed
	if errors.As(err, &writeErr) {
		c2, e := s.connect(ctx)
		if e != nil {
			if parent.Err() != nil {
				return DaemonResponse{}, parent.Err()
			}
			var netErr net.Error
			if ctx.Err() != nil || (errors.As(e, &netErr) && netErr.Timeout()) {
				return DaemonResponse{}, LinkTimeout{}
			}
			return DaemonResponse{}, e
		}
		defer c2.conn.Close()
		response, err = c2.request(ctx, command)
		if parent.Err() != nil {
			return DaemonResponse{}, parent.Err()
		}
		return response, err
	}
	return response, err
}
func (s *SupervisorLink) RequestSuccess(command any, timeout time.Duration) (any, error) {
	return s.RequestSuccessContext(context.Background(), command, timeout)
}

func (s *SupervisorLink) RequestSuccessContext(ctx context.Context, command any, timeout time.Duration) (any, error) {
	r, err := s.requestSuccessful(ctx, command, timeout)
	if err != nil {
		return nil, err
	}
	return r.Data, nil
}

// RequestSuccessRaw retains the supervisor's JSON object ordering in successful data.
func (s *SupervisorLink) RequestSuccessRaw(command any, timeout time.Duration) (json.RawMessage, error) {
	r, err := s.requestSuccessful(context.Background(), command, timeout)
	if err != nil {
		return nil, err
	}
	return r.dataRaw, nil
}

func (s *SupervisorLink) requestSuccessful(ctx context.Context, command any, timeout time.Duration) (DaemonResponse, error) {
	r, err := s.RequestContext(ctx, command, timeout)
	if err != nil {
		return DaemonResponse{}, err
	}
	if !r.Success {
		if r.Error != nil {
			return DaemonResponse{}, errors.New(*r.Error)
		}
		return DaemonResponse{}, errors.New("request failed")
	}
	return r, nil
}
