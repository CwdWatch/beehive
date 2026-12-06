package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestWorkerResponseFrameWireHeader(t *testing.T) {
	ok := true
	frame := WorkerResponseFrame{OutboundType: "response", RequestID: "req", OK: &ok, Payload: json.RawMessage(`{"result":1}`)}
	got, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"outboundType":"response","requestId":"req","ok":true}` {
		t.Fatalf("got %s", got)
	}
	decoded, err := WorkerEventPayload(frame.Payload)
	if err != nil || string(decoded) != string(frame.Payload) {
		t.Fatalf("payload %s, err %v", decoded, err)
	}
	if _, err := WorkerEventPayload([]byte("{")); err == nil {
		t.Fatal("malformed payload accepted")
	}
}

func TestDecodeWorkerFrameHeaderClassifiesKnownAndUnknownKinds(t *testing.T) {
	header, err := DecodeWorkerFrameHeader([]byte(`{"outboundType":"response","requestId":"r","ok":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if header.Kind() != WorkerOutboundResponse || header.RequestID != "r" || header.OK == nil || !*header.OK {
		t.Fatalf("header %+v", header)
	}
	unknown, err := DecodeWorkerFrameHeader([]byte(`{"outboundType":"future_kind"}`))
	if err != nil || unknown.Kind() != WorkerOutboundUnknown {
		t.Fatalf("unknown=%+v err=%v", unknown, err)
	}
}

type pumpWriterFake struct{ calls int }

func (w *pumpWriterFake) WriteFrame(_ context.Context, header, payload []byte) error {
	w.calls++
	if w.calls == 1 {
		var got map[string]string
		if err := json.Unmarshal(header, &got); err != nil {
			return err
		}
		if got["kind"] != "command" || got["requestId"] != "1" || got["commandType"] != "prompt" {
			return errors.New("wrong frame header")
		}
		if string(payload) != `{"text":"x"}` {
			return errors.New("wrong frame payload")
		}
		return errors.New("disconnected")
	}
	return nil
}

type writerOpsFake struct {
	queue  chan WorkerRequest
	failed []string
	lost   bool
}

func (o *writerOpsFake) FailUnsentWorkerRequest(_ context.Context, _ *ResidentWorker, id string) {
	o.failed = append(o.failed, id)
}
func (o *writerOpsFake) CloseWorkerRequestQueue() { close(o.queue) }
func (o *writerOpsFake) NoteWorkerConnectionLost(context.Context, *ResidentWorker, uint64) {
	o.lost = true
}

func TestWorkerWriterPumpFailsCurrentAndQueuedRequestsOnDisconnect(t *testing.T) {
	queue := make(chan WorkerRequest, 2)
	queue <- WorkerRequest{RequestID: "1", CommandType: "prompt", Payload: json.RawMessage(`{"text":"x"}`)}
	queue <- WorkerRequest{RequestID: "2", CommandType: "prompt"}
	ops := &writerOpsFake{queue: queue}
	RunWorkerWriterPump(context.Background(), &pumpWriterFake{}, queue, &ResidentWorker{}, 9, ops)
	if !reflect.DeepEqual(ops.failed, []string{"1", "2"}) || !ops.lost {
		t.Fatalf("failed=%v lost=%v", ops.failed, ops.lost)
	}
}

type pumpReaderFake struct{ done bool }

func (r *pumpReaderFake) ReadFrame(context.Context) ([]byte, []byte, error) {
	if r.done {
		return nil, nil, io.EOF
	}
	r.done = true
	return []byte(`{"outboundType":"session_event"}`), []byte(`{}`), nil
}

type readerOpsFake struct {
	calls   []string
	current bool
}

func (o *readerOpsFake) HandleWorkerFrame(context.Context, *ResidentWorker, uint64, []byte, []byte) {
	o.calls = append(o.calls, "frame")
}
func (o *readerOpsFake) RejectPendingWorkerRequests(context.Context, *ResidentWorker, uint64) {
	o.calls = append(o.calls, "reject")
}
func (o *readerOpsFake) WorkerConnectionIsCurrent(*ResidentWorker, uint64) bool { return o.current }
func (o *readerOpsFake) NoteWorkerConnectionLost(context.Context, *ResidentWorker, uint64) {
	o.calls = append(o.calls, "lost")
}
func (o *readerOpsFake) DeclareWorkerCompactionTerminal(context.Context, *ResidentWorker) {
	o.calls = append(o.calls, "terminal")
}
func TestWorkerReaderPumpSettlesOnlyCurrentConnection(t *testing.T) {
	ops := &readerOpsFake{current: true}
	RunWorkerReaderPump(context.Background(), &pumpReaderFake{}, &ResidentWorker{}, 4, ops)
	want := []string{"frame", "reject", "lost", "terminal"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("calls=%v want=%v", ops.calls, want)
	}
}

type dispatchOpsFake struct {
	current bool
	calls   []string
	reply   WorkerRelay
}

func (o *dispatchOpsFake) ResolvePendingWorkerReply(_ context.Context, _ *ResidentWorker, _ string, r WorkerRelay) {
	o.calls = append(o.calls, "reply")
	o.reply = r
}
func (o *dispatchOpsFake) WorkerConnectionIsCurrent(*ResidentWorker, uint64) bool { return o.current }
func (o *dispatchOpsFake) ObserveWorkerCompactionEvent(_ context.Context, _ *ResidentWorker, active, kind, _ string) error {
	o.calls = append(o.calls, "compaction:"+active+":"+kind)
	return nil
}
func (o *dispatchOpsFake) PublishWorkerSessionEvent(_ context.Context, id string, _ json.RawMessage) {
	o.calls = append(o.calls, "session:"+id)
}
func (o *dispatchOpsFake) InvalidateWorkerHeartbeats(*ResidentWorker) {
	o.calls = append(o.calls, "invalidate")
}
func (o *dispatchOpsFake) BroadcastWorkerEvent(context.Context, json.RawMessage) {
	o.calls = append(o.calls, "broadcast")
}
func TestDispatchWorkerFrameRoutesResponsesAndLiveSessionEvents(t *testing.T) {
	ops := &dispatchOpsFake{current: true}
	resident := &ResidentWorker{}
	DispatchWorkerFrame(context.Background(), ops, resident, 2, []byte(`{"outboundType":"response","requestId":"r","ok":true}`), []byte(` {"ok":true} `))
	if !reflect.DeepEqual(ops.calls, []string{"reply"}) || string(ops.reply.Payload) != ` {"ok":true} ` || ops.reply.Success == nil || !*ops.reply.Success {
		t.Fatalf("reply=%+v calls=%v", ops.reply, ops.calls)
	}
	ops.calls = nil
	DispatchWorkerFrame(context.Background(), ops, resident, 2, []byte(`{"outboundType":"session_event"}`), []byte(`{"activeSessionId":"s","event":{"type":"compaction_start"}}`))
	want := []string{"compaction:s:compaction_start", "session:s"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("calls=%v want=%v", ops.calls, want)
	}
	ops.calls = nil
	DispatchWorkerFrame(context.Background(), ops, resident, 2, []byte(`{"outboundType":"heartbeats_changed"}`), []byte(`{"type":"heartbeats_changed"}`))
	want = []string{"invalidate", "broadcast"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("calls=%v want=%v", ops.calls, want)
	}
}
