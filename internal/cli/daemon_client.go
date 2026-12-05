package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
)

const daemonRequestTimeout = 30 * time.Second
const daemonHelloTimeout = 15 * time.Second

var daemonClientCounter atomic.Uint64

type DaemonClient struct {
	socket        string
	conn          net.Conn
	reader        *bufio.Reader
	hello         json.RawMessage
	closingReason string
	requestID     uint64
	clientID      string
}
type daemonProtocol struct {
	Name    string `json:"name"`
	Version uint64 `json:"version"`
}

func ConnectDaemonClient(socket string) (*DaemonClient, error) {
	c, e := connectDaemonRaw(socket)
	if e != nil {
		return nil, fmt.Errorf("Failed to connect to the Beehive daemon: %s. %s", nodeConnectError(e, socket), daemonEndpointDetails(socket))
	}
	return c, nil
}
func ConnectDaemonProbe(socket string) (*DaemonClient, error) { return connectDaemonRaw(socket) }
func connectDaemonRaw(socket string) (*DaemonClient, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, e := types.ConnectTransport(ctx, socket)
	if e != nil {
		return nil, e
	}
	return &DaemonClient{socket: socket, conn: c, reader: bufio.NewReader(c), clientID: fmt.Sprintf("daemon-client:%d", daemonClientCounter.Add(1))}, nil
}
func (c *DaemonClient) Close() error { return c.conn.Close() }
func (c *DaemonClient) WaitForHello(timeout time.Duration) (json.RawMessage, error) {
	if len(c.hello) > 0 {
		return append(json.RawMessage(nil), c.hello...), nil
	}
	deadline := time.Now().Add(timeout)
	for {
		line, e := c.readLine(deadline, timeout, "waiting for the Beehive daemon handshake")
		if e != nil {
			return nil, e
		}
		var v map[string]json.RawMessage
		if json.Unmarshal(line, &v) != nil {
			continue
		}
		var typ string
		_ = json.Unmarshal(v["type"], &typ)
		if typ == "daemon_hello" {
			c.hello = append(json.RawMessage(nil), line...)
			return c.hello, nil
		}
	}
}
func (c *DaemonClient) Request(command any) (json.RawMessage, error) {
	return c.RequestWithTimeout(command, daemonRequestTimeout)
}
func (c *DaemonClient) RequestWithTimeout(command any, timeout time.Duration) (json.RawMessage, error) {
	var body map[string]json.RawMessage
	encoded, e := json.Marshal(command)
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(encoded, &body); e != nil || body == nil {
		return nil, fmt.Errorf("invalid daemon command")
	}
	var typ string
	_ = json.Unmarshal(body["type"], &typ)
	if typ == "" {
		_ = json.Unmarshal(body["command"], &typ)
	}
	hello, e := c.WaitForHello(daemonHelloTimeout)
	if e != nil {
		return nil, e
	}
	var hv struct {
		Protocol daemonProtocol `json:"protocol"`
	}
	if json.Unmarshal(hello, &hv) != nil || hv.Protocol.Name == "" {
		return nil, fmt.Errorf("invalid daemon hello")
	}
	if hv.Protocol.Version < 7 {
		return nil, fmt.Errorf("The running Beehive daemon does not support %s.", typ)
	}
	c.requestID++
	id := fmt.Sprintf("daemon_%d", c.requestID)
	idRaw, _ := json.Marshal(id)
	body["id"] = idRaw
	env, _ := json.Marshal(map[string]any{"type": "command", "id": id, "protocol": hv.Protocol, "clientId": c.clientID, "command": body})
	if _, e = c.conn.Write(append(env, '\n')); e != nil {
		return nil, e
	}
	deadline := time.Now().Add(timeout)
	for {
		line, e := c.readLine(deadline, timeout, "waiting for the Beehive daemon response to "+strconvQuote(typ))
		if e != nil {
			return nil, e
		}
		var v map[string]json.RawMessage
		if json.Unmarshal(line, &v) != nil {
			continue
		}
		var msgType, gotID string
		_ = json.Unmarshal(v["type"], &msgType)
		_ = json.Unmarshal(v["id"], &gotID)
		switch msgType {
		case "daemon_hello":
			c.hello = line
		case "daemon_closing":
			_ = json.Unmarshal(v["reason"], &c.closingReason)
		case "response":
			if gotID == id {
				return line, nil
			}
		}
	}
}
func (c *DaemonClient) readLine(deadline time.Time, timeout time.Duration, what string) (json.RawMessage, error) {
	for {
		readDeadline := time.Now().Add(50 * time.Millisecond)
		if deadline.Before(readDeadline) {
			readDeadline = deadline
		}
		_ = c.conn.SetReadDeadline(readDeadline)
		line, e := c.reader.ReadBytes('\n')
		if e == nil {
			if strings.TrimSpace(string(line)) != "" {
				return json.RawMessage(line), nil
			}
			continue
		}
		if errors.Is(e, os.ErrDeadlineExceeded) || errors.Is(e, context.DeadlineExceeded) {
			if !time.Now().Before(deadline) {
				reason := ""
				if c.closingReason != "" {
					reason = " Reason: " + c.closingReason + "."
				}
				return nil, fmt.Errorf("Timed out after %dms %s.%s %s", timeout.Milliseconds(), what, reason, daemonEndpointDetails(c.socket))
			}
			continue
		}
		if errors.Is(e, io.EOF) {
			reason := ""
			if c.closingReason != "" {
				reason = " Reason: " + c.closingReason + "."
			}
			return nil, fmt.Errorf("Connection to the Beehive daemon closed.%s %s", reason, daemonEndpointDetails(c.socket))
		}
		return nil, fmt.Errorf("daemon socket error: %w", e)
	}
}
func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }
func nodeConnectError(err error, path string) string {
	if errors.Is(err, os.ErrNotExist) {
		return "connect ENOENT " + path
	}
	if strings.Contains(strings.ToLower(err.Error()), "refused") {
		return "connect ECONNREFUSED " + path
	}
	if errors.Is(err, os.ErrPermission) {
		return "connect EACCES " + path
	}
	return err.Error()
}
func daemonSocketPath(dir, name string) string { return filepath.Join(dir, name) }

func daemonEndpointDetails(socket string) string {
	return fmt.Sprintf("Socket: %s. Daemon log: %s.", socket, daemon.DaemonLogPath(socket, GetAgentDir()))
}
