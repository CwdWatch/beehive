package daemon

import (
	"context"
	"encoding/json"
	"fmt"
)

// WorkerResponseFrame encodes the routing header for a response sent by a worker.
// The payload remains opaque bytes, as it does on the private worker transport.
type WorkerResponseFrame struct {
	OutboundType    string          `json:"outboundType"`
	RequestID       string          `json:"requestId"`
	OK              *bool           `json:"ok,omitempty"`
	ActiveSessionID *string         `json:"activeSessionId,omitempty"`
	Payload         json.RawMessage `json:"-"`
}

// WorkerEventPayload safely decodes a worker event payload, rejecting malformed JSON.
func WorkerEventPayload(payload []byte) (json.RawMessage, error) {
	if !json.Valid(payload) {
		return nil, &json.SyntaxError{}
	}
	return append(json.RawMessage(nil), payload...), nil
}

// WorkerOutboundKind mirrors the worker-pump dispatch branches. Unknown kinds are
// ignored rather than treated as events, matching the supervisor wire reader.
type WorkerOutboundKind uint8

const (
	WorkerOutboundUnknown WorkerOutboundKind = iota
	WorkerOutboundResponse
	WorkerOutboundSessionEvent
	WorkerOutboundSideQuestion
	WorkerOutboundHeartbeatsChanged
)

type WorkerFrameHeader struct {
	OutboundType    string  `json:"outboundType"`
	RequestID       string  `json:"requestId"`
	OK              *bool   `json:"ok"`
	ActiveSessionID *string `json:"activeSessionId"`
}

func (h WorkerFrameHeader) Kind() WorkerOutboundKind {
	switch h.OutboundType {
	case "response":
		return WorkerOutboundResponse
	case "session_event":
		return WorkerOutboundSessionEvent
	case "side_question_event":
		return WorkerOutboundSideQuestion
	case "heartbeats_changed":
		return WorkerOutboundHeartbeatsChanged
	default:
		return WorkerOutboundUnknown
	}
}

// DecodeWorkerFrameHeader decodes only the routing header; the private frame's
// payload remains byte-preserving and is decoded only by the selected route.
func DecodeWorkerFrameHeader(raw []byte) (WorkerFrameHeader, error) {
	var header WorkerFrameHeader
	if err := json.Unmarshal(raw, &header); err != nil {
		return WorkerFrameHeader{}, fmt.Errorf("decode worker frame header: %w", err)
	}
	return header, nil
}

// WorkerPumpWriter writes one private-protocol frame atomically; implementations
// enforce the configured size limits and framing convention.
type WorkerPumpWriter interface {
	WriteFrame(context.Context, []byte, []byte) error
}
type WorkerPumpReader interface {
	ReadFrame(context.Context) ([]byte, []byte, error)
}

type WorkerWriterPumpOperations interface {
	FailUnsentWorkerRequest(context.Context, *ResidentWorker, string)
	NoteWorkerConnectionLost(context.Context, *ResidentWorker, uint64)
}

// RunWorkerWriterPump drains requests until closure. A failed frame and every
// request still queued are provably unsent and receive retryable failure.
func RunWorkerWriterPump(ctx context.Context, writer WorkerPumpWriter, requests <-chan WorkerRequest, resident *ResidentWorker, epoch uint64, ops WorkerWriterPumpOperations) {
	defer ops.NoteWorkerConnectionLost(ctx, resident, epoch)
	for {
		select {
		case <-ctx.Done():
			return
		case request, ok := <-requests:
			if !ok {
				return
			}
			header, err := json.Marshal(map[string]string{"kind": "command", "requestId": request.RequestID, "commandType": request.CommandType})
			if err == nil {
				err = writer.WriteFrame(ctx, header, request.Payload)
			}
			if err == nil {
				continue
			}
			ops.FailUnsentWorkerRequest(ctx, resident, request.RequestID)
			for {
				select {
				case pending, ok := <-requests:
					if !ok {
						return
					}
					ops.FailUnsentWorkerRequest(ctx, resident, pending.RequestID)
				default:
					return
				}
			}
		}
	}
}

type WorkerReaderPumpOperations interface {
	HandleWorkerFrame(context.Context, *ResidentWorker, uint64, []byte, []byte)
	RejectPendingWorkerRequests(context.Context, *ResidentWorker, uint64)
	WorkerConnectionIsCurrent(*ResidentWorker, uint64) bool
	NoteWorkerConnectionLost(context.Context, *ResidentWorker, uint64)
	DeclareWorkerCompactionTerminal(context.Context, *ResidentWorker)
}

// RunWorkerReaderPump routes each frame and then settles pending requests and
// terminal compaction state when EOF or a framing error closes the connection.
func RunWorkerReaderPump(ctx context.Context, reader WorkerPumpReader, resident *ResidentWorker, epoch uint64, ops WorkerReaderPumpOperations) {
	for {
		header, payload, err := reader.ReadFrame(ctx)
		if err != nil {
			break
		}
		ops.HandleWorkerFrame(ctx, resident, epoch, header, payload)
	}
	if ops.WorkerConnectionIsCurrent(resident, epoch) {
		ops.RejectPendingWorkerRequests(ctx, resident, epoch)
	}
	ops.NoteWorkerConnectionLost(ctx, resident, epoch)
	if ops.WorkerConnectionIsCurrent(resident, epoch) {
		ops.DeclareWorkerCompactionTerminal(ctx, resident)
	}
}

// WorkerFrameDispatchOperations provide the resident-specific pending map,
// compaction journal and client event fanout used by the frame reader.
type WorkerFrameDispatchOperations interface {
	ResolvePendingWorkerReply(context.Context, *ResidentWorker, string, WorkerRelay)
	WorkerConnectionIsCurrent(*ResidentWorker, uint64) bool
	ObserveWorkerCompactionEvent(context.Context, *ResidentWorker, string, string, string) error
	PublishWorkerSessionEvent(context.Context, string, json.RawMessage)
	InvalidateWorkerHeartbeats(*ResidentWorker)
	BroadcastWorkerEvent(context.Context, json.RawMessage)
}

// DispatchWorkerFrame mirrors the reader's routing branches. Replies retain their
// exact payload bytes; malformed non-response payloads and unrecognized kinds drop.
func DispatchWorkerFrame(ctx context.Context, ops WorkerFrameDispatchOperations, resident *ResidentWorker, epoch uint64, headerBytes, payload []byte) {
	header, err := DecodeWorkerFrameHeader(headerBytes)
	if err != nil {
		return
	}
	if header.Kind() == WorkerOutboundResponse {
		ops.ResolvePendingWorkerReply(ctx, resident, header.RequestID, WorkerRelay{Success: header.OK, ActiveSessionID: header.ActiveSessionID, Payload: append([]byte(nil), payload...)})
		return
	}
	data, err := WorkerEventPayload(payload)
	if err != nil {
		return
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return
	}
	active := pumpJSONString(object["activeSessionId"])
	switch header.Kind() {
	case WorkerOutboundSessionEvent:
		if event, ok := object["event"]; ok && ops.WorkerConnectionIsCurrent(resident, epoch) {
			var eventObject map[string]json.RawMessage
			if json.Unmarshal(event, &eventObject) == nil {
				eventType := pumpJSONString(eventObject["type"])
				if eventType == "compaction_start" || eventType == "compaction_end" {
					_ = ops.ObserveWorkerCompactionEvent(ctx, resident, active, eventType, pumpJSONString(eventObject["reason"]))
				}
			}
		}
		if active != "" {
			ops.PublishWorkerSessionEvent(ctx, active, data)
		}
	case WorkerOutboundSideQuestion:
		if active != "" {
			ops.PublishWorkerSessionEvent(ctx, active, data)
		}
	case WorkerOutboundHeartbeatsChanged:
		ops.InvalidateWorkerHeartbeats(resident)
		ops.BroadcastWorkerEvent(ctx, data)
	}
}

func pumpJSONString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}
