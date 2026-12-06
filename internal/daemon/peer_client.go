package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const PeerDeliveryTimeout = 15 * time.Second

type PeerDeliveryOutcomeKind uint8

const (
	PeerDeliveryAnswered PeerDeliveryOutcomeKind = iota
	PeerDeliveryNotEstablished
	PeerDeliveryLost
)

type PeerDeliveryOutcome struct {
	Kind     PeerDeliveryOutcomeKind
	Response any
}

// PeerDeliveryTransport is the one-shot peer connection's ordered stages.
type PeerDeliveryTransport interface {
	Hello(context.Context) error
	Authenticate(context.Context, PeerTransportTicket) error
	Deliver(context.Context, PeerTransportTicket, string, map[string]any, string, string) (any, error)
	Close() error
}

// DeliverMessageOverPeerTransport distinguishes pre-delivery failures from uncertain delivery.
func DeliverMessageOverPeerTransport(ctx context.Context, ticket PeerTransportTicket, message string, sender map[string]any, deliveryMode, priority string, transport PeerDeliveryTransport) PeerDeliveryOutcome {
	ctx, cancel := context.WithTimeout(ctx, PeerDeliveryTimeout)
	defer cancel()
	defer transport.Close()
	err := transport.Hello(ctx)
	if err == nil {
		err = transport.Authenticate(ctx, ticket)
	}
	if err != nil {
		// The socket deadline can fire before the context timer marks it expired.
		deadline, _ := ctx.Deadline()
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return PeerDeliveryOutcome{Kind: PeerDeliveryLost}
		}
		return PeerDeliveryOutcome{Kind: PeerDeliveryNotEstablished}
	}
	response, err := transport.Deliver(ctx, ticket, message, sender, deliveryMode, priority)
	if err != nil {
		return PeerDeliveryOutcome{Kind: PeerDeliveryLost}
	}
	return PeerDeliveryOutcome{Kind: PeerDeliveryAnswered, Response: response}
}

// NewPeerDeliveryTransport creates a lazy one-shot connection to the ticket's worker socket.
func NewPeerDeliveryTransport(ticket PeerTransportTicket) (PeerDeliveryTransport, error) {
	if ticket.SocketPath == "" {
		return nil, errors.New("peer worker socket path is empty")
	}
	return &peerSocketDeliveryTransport{ticket: ticket}, nil
}

type peerSocketDeliveryTransport struct {
	ticket PeerTransportTicket
	conn   net.Conn
	reader *types.PrivateFrameReader
}

func (t *peerSocketDeliveryTransport) Hello(ctx context.Context) error {
	if t.conn == nil {
		conn, err := types.ConnectTransport(ctx, t.ticket.SocketPath)
		if err != nil {
			return err
		}
		t.conn = conn
		t.reader = types.NewPrivateFrameReader(conn, types.DefaultPrivateFrameLimits)
	}
	stop := peerContextDeadline(ctx, t.conn)
	defer stop()
	_, err := t.readFrame()
	return err
}

func (t *peerSocketDeliveryTransport) Authenticate(ctx context.Context, ticket PeerTransportTicket) error {
	response, err := t.request(ctx, "peer_auth", map[string]any{
		"type":             "peer_auth",
		"grantId":          ticket.GrantID,
		"token":            ticket.Token,
		"workerInstanceId": ticket.WorkerInstanceID,
		"purpose":          PeerPurposeWorker,
	})
	if err != nil {
		return err
	}
	if !response.Success {
		return errors.New("Peer authentication failed")
	}
	return nil
}

func (t *peerSocketDeliveryTransport) Deliver(ctx context.Context, ticket PeerTransportTicket, message string, sender map[string]any, deliveryMode, priority string) (any, error) {
	payload := map[string]any{
		"type":                  "worker_deliver_message",
		"targetActiveSessionId": ticket.ActiveSessionID,
		"message":               message,
		"sender":                sender,
		"priority":              priority,
	}
	if deliveryMode != "" {
		payload["deliveryMode"] = deliveryMode
	}
	response, err := t.request(ctx, "worker_deliver_message", payload)
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (t *peerSocketDeliveryTransport) Close() error {
	if t.conn == nil {
		return nil
	}
	return t.conn.Close()
}

func (t *peerSocketDeliveryTransport) request(ctx context.Context, command string, payload any) (DaemonResponse, error) {
	if t.conn == nil || t.reader == nil {
		return DaemonResponse{}, errors.New("peer worker connection is not established")
	}
	requestID := NewDisplayID()
	header, err := json.Marshal(map[string]any{"kind": "command", "requestId": requestID, "commandType": command})
	if err != nil {
		return DaemonResponse{}, fmt.Errorf("serialize peer command header: %w", err)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return DaemonResponse{}, fmt.Errorf("serialize peer command: %w", err)
	}
	stop := peerContextDeadline(ctx, t.conn)
	defer stop()
	if err := types.WriteFrame(t.conn, header, body, types.DefaultPrivateFrameLimits); err != nil {
		return DaemonResponse{}, fmt.Errorf("write peer command: %w", err)
	}
	for {
		frame, err := t.readFrame()
		if err != nil {
			return DaemonResponse{}, err
		}
		var routing struct {
			RequestID    string `json:"requestId"`
			OutboundType string `json:"outboundType"`
		}
		if json.Unmarshal(frame.Header, &routing) == nil && routing.RequestID == requestID && routing.OutboundType == "response" {
			response, err := decodeWorkerResponse(frame.Payload)
			if err != nil {
				return DaemonResponse{}, fmt.Errorf("parse peer response: %w", err)
			}
			return response, nil
		}
	}
}

func (t *peerSocketDeliveryTransport) readFrame() (types.PrivateFrame, error) {
	frame, ok, err := t.reader.ReadFrame()
	if err != nil {
		return types.PrivateFrame{}, err
	}
	if !ok {
		return types.PrivateFrame{}, errors.New("peer worker closed the connection")
	}
	return frame, nil
}

func peerContextDeadline(ctx context.Context, conn net.Conn) func() bool {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Time{})
	}
	return context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
}
