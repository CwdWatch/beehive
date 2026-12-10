package daemon

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestUncreatedWorkerValidatesRecoveryJournalAtListenerStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{SocketPath: filepath.Join(dir, "worker.sock"), RecoveryJournalPath: path}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := worker.ServeConnections(ctx); err == nil || !strings.Contains(err.Error(), "open worker recovery journal") {
		t.Fatalf("listener startup error = %v", err)
	}
	if _, err := os.Lstat(worker.Config.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("failed listener left socket behind: %v", err)
	}
}

func TestAuthenticateWorkerPayloadRequiresSupervisorIdentity(t *testing.T) {
	config := WorkerConfig{Token: "secret", WorkerInstanceID: "worker-1"}
	valid := json.RawMessage(`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock","workerInstanceId":"worker-1"}`)
	if err := AuthenticateWorkerPayload(config, valid); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"token":"secret","supervisorGeneration":null,"supervisorPid":123,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":0,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":null}`,
		`{"token":"bad","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock"}`,
		`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/tmp/sock","workerInstanceId":"other"}`,
	} {
		if err := AuthenticateWorkerPayload(config, json.RawMessage(payload)); err == nil {
			t.Fatalf("accepted %s", payload)
		}
	}
}

func TestWorkerEventPumpSequencesAndSubscriberEntry(t *testing.T) {
	pump := NewEventPump()
	first, entry, unsubscribe := pump.SubscribeFrom()
	defer unsubscribe()
	if entry != 1 {
		t.Fatalf("first entry sequence = %d, want 1", entry)
	}
	pump.Send(SessionEventFrame([]byte(`{"type":"one"}`)))
	frame := <-first
	if frame.Seq != 1 || pump.CurrentSeq() != 1 {
		t.Fatalf("frame/current sequence = %d/%d, want 1/1", frame.Seq, pump.CurrentSeq())
	}
	second, nextEntry, stop := pump.SubscribeFrom()
	defer stop()
	if nextEntry != 2 {
		t.Fatalf("late subscriber entry sequence = %d, want 2", nextEntry)
	}
	pump.Send(HeartbeatsChangedFrame())
	if got := (<-second).Seq; got != 2 {
		t.Fatalf("late subscriber observed sequence %d, want 2", got)
	}
}

func TestConnectionSinkWaitFlushedHandlesGateAndClose(t *testing.T) {
	sink := NewConnectionSink(5)
	if !sink.WaitFlushedFor(4, time.Second) {
		t.Fatal("gate before entry sequence should already be satisfied")
	}
	if sink.WaitFlushedFor(5, time.Millisecond) {
		t.Fatal("unflushed gate unexpectedly succeeded")
	}
	sink.MarkClosed()
	if sink.WaitFlushedFor(5, time.Second) {
		t.Fatal("closed fanout must not report an unflushed gate as complete")
	}
}

func TestWorkerPeerGrantIsBoundAndSingleUse(t *testing.T) {
	worker := NewWorker(WorkerConfig{WorkerInstanceID: "w1", ActiveSessionID: "s1"}, nil)
	worker.Core.Created = true
	expiry := time.Now().Add(10 * time.Second).UTC().Format(time.RFC3339Nano)
	grant := PeerGrant{GrantID: "grant-1", Token: "token-1", WorkerInstanceID: "w1", ActiveSessionID: "s1", Purpose: PeerPurposeSessionClient, ExpiresAt: expiry, IssuerGeneration: "g1"}
	if err := worker.RegisterPeerGrant(grant, "g1"); err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(`{"type":"peer_auth","grantId":"grant-1","token":"token-1","workerInstanceId":"w1","purpose":"session_client"}`)
	got, err := worker.AuthenticatePeerPayload(payload)
	if err != nil || got.GrantID != grant.GrantID {
		t.Fatalf("auth %v %v", got, err)
	}
	if _, err := worker.AuthenticatePeerPayload(payload); err == nil {
		t.Fatal("peer grant was reusable")
	}
}

func TestPeerGrantStoreBurnsFailedPresentationAndChecksExpiry(t *testing.T) {
	now := uint64(1_000_000)
	grantContext := GrantContext{WorkerInstanceID: "w1", ActiveSessionID: "s1", SessionCreated: true}
	grant := PeerGrant{
		GrantID: "g1", Token: "secret", WorkerInstanceID: "w1", ActiveSessionID: "s1",
		Purpose: PeerPurposeSessionClient, ExpiresAt: time.UnixMilli(int64(now + 10_000)).UTC().Format(time.RFC3339Nano),
		IssuerGeneration: "generation-1",
	}
	store := NewPeerGrantStore()
	if err := store.Register(grant, grantContext, "generation-1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(grant.GrantID, "wrong", "w1", grant.Purpose, grantContext, now); err == nil || err.Error() != PeerAuthFailed {
		t.Fatalf("wrong-token authentication error = %v, want peer authentication failure", err)
	}
	if _, err := store.Authenticate(grant.GrantID, "secret", "w1", grant.Purpose, grantContext, now); err == nil || err.Error() != PeerAuthFailed {
		t.Fatalf("retry after wrong-token authentication error = %v, want burned grant", err)
	}

	grant.GrantID = "g2"
	if err := store.Register(grant, grantContext, "generation-1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(grant.GrantID, "secret", "w1", grant.Purpose, grantContext, now+10_000); err == nil || err.Error() != PeerAuthFailed {
		t.Fatalf("expired authentication error = %v, want peer authentication failure", err)
	}
}

func TestPeerCommandParsersAndGates(t *testing.T) {
	if _, err := parsePeerAuth(json.RawMessage(`{"type":"worker_auth"}`)); err == nil || err.Error() != PeerAuthFailed {
		t.Fatalf("parsePeerAuth() error = %v, want peer authentication failure", err)
	}
	if _, err := parsePeerGrantRegistration(json.RawMessage(`{"type":"create","grant":{}}`)); err == nil || err.Error() != PeerGrantInvalid {
		t.Fatalf("parsePeerGrantRegistration() error = %v, want invalid grant", err)
	}

	grant := PeerGrant{ActiveSessionID: "s1"}
	attach := json.RawMessage(`{"activeSessionId":"s1"}`)
	if !peerCommandAllowed("attach", attach, grant) || peerCommandAllowed("shutdown", attach, grant) {
		t.Fatal("session-client command gate did not enforce the session-plane boundary")
	}
	delivery := json.RawMessage(`{"targetActiveSessionId":"s1"}`)
	if !workerPeerCommandAllowed("worker_deliver_message", delivery, grant) || workerPeerCommandAllowed("get_state", delivery, grant) {
		t.Fatal("peer-worker command gate did not restrict delivery")
	}
}

func TestWorkerConnectionEventStreamFollowsRoleAndAttach(t *testing.T) {
	connection := &workerConnection{role: workerSessionClient}
	if connection.streamsEvents() {
		t.Fatal("unattached session client streamed events")
	}
	connection.setAttached(true)
	if !connection.streamsEvents() {
		t.Fatal("attached session client did not stream events")
	}
	connection.setAttached(false)
	connection.setRole(workerPeer)
	if connection.streamsEvents() {
		t.Fatal("peer worker streamed session events")
	}
	connection.setRole(workerSupervisor)
	if !connection.streamsEvents() {
		t.Fatal("supervisor did not stream events")
	}
}

func TestWorkerDisconnectReleasesAttachmentAndWakesRunner(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Created = true
	workerSide, clientSide := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- worker.HandleWorkerConnection(context.Background(), workerSide) }()
	if _, err := readWorkerFrame(clientSide); err != nil {
		t.Fatal(err)
	}
	worker.lockCore()
	var token string
	for id := range worker.connectionSinks {
		token = id
	}
	worker.unlockCore()
	if token == "" || !worker.RetainSessionClients(token, []string{"client"}) {
		t.Fatal("failed to retain connection attachment")
	}
	_ = clientSide.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	worker.lockCore()
	attached := len(worker.Core.AttachedClientIDs)
	worker.unlockCore()
	if attached != 0 {
		t.Fatalf("disconnect left %d attached clients", attached)
	}
	select {
	case <-worker.Work:
	default:
		t.Fatal("disconnect did not wake the runner")
	}
}

func TestWorkerPrivateResponseOverUnixTransport(t *testing.T) {
	dir, err := os.MkdirTemp("", "bh-worker-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "w.sock")
	listener, err := types.BindTransport(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	worker := NewWorker(WorkerConfig{SocketPath: path, Token: "secret", WorkerInstanceID: "w1"}, nil)
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			err = worker.HandleWorkerConnection(context.Background(), conn)
		}
		done <- err
	}()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkerFrame(conn); err != nil {
		t.Fatal(err)
	}
	header := []byte(`{"kind":"command","requestId":"req-1","commandType":"worker_auth"}`)
	payload := []byte(`{"token":"secret","supervisorGeneration":"g1","supervisorPid":123,"supervisorSocketPath":"/dev/shm/s","workerInstanceId":"w1"}`)
	if err := types.WriteFrame(conn, header, payload, types.DefaultPrivateFrameLimits); err != nil {
		t.Fatal(err)
	}
	frame, err := readWorkerFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	var routing struct {
		Kind         string `json:"kind"`
		RequestID    string `json:"requestId"`
		OutboundType string `json:"outboundType"`
	}
	if err := json.Unmarshal(frame.Header, &routing); err != nil {
		t.Fatal(err)
	}
	if routing.Kind != "outbound" || routing.RequestID != "req-1" || routing.OutboundType != "response" {
		t.Fatalf("routing = %s", frame.Header)
	}
	var response struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Command string `json:"command"`
		Success bool   `json:"success"`
	}
	if err := json.Unmarshal(frame.Payload, &response); err != nil {
		t.Fatal(err)
	}
	if response.Type != "response" || response.ID != "req-1" || response.Command != "worker_auth" || !response.Success {
		t.Fatalf("response = %s", frame.Payload)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWorkerPrivateResponseUsesRustCommandField(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	workerSide, supervisorSide := net.Pipe()
	defer workerSide.Close()
	defer supervisorSide.Close()
	connection := &workerConnection{worker: worker, conn: workerSide, sink: NewConnectionSink(1)}
	written := make(chan struct{})
	go func() {
		connection.writeSuccess("request-1", "worker_auth", map[string]any{"capabilities": []string{"agent_roster"}})
		close(written)
	}()

	frame, err := readWorkerFrame(supervisorSide)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-written:
	case <-time.After(time.Second):
		t.Fatal("worker response write did not finish")
	}
	var header struct {
		Kind         string `json:"kind"`
		RequestID    string `json:"requestId"`
		OutboundType string `json:"outboundType"`
	}
	if err := json.Unmarshal(frame.Header, &header); err != nil {
		t.Fatal(err)
	}
	if header.Kind != "outbound" || header.RequestID != "request-1" || header.OutboundType != "response" {
		t.Fatalf("private response header = %+v", header)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(frame.Payload, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["type"]) != `"response"` {
		t.Fatalf("private response payload missing response type: %s", frame.Payload)
	}
	var payload struct {
		ID      string `json:"id"`
		Command string `json:"command"`
		Success bool   `json:"success"`
		Data    struct {
			Capabilities []string `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(frame.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != "request-1" || payload.Command != "worker_auth" || !payload.Success || len(payload.Data.Capabilities) != 1 || payload.Data.Capabilities[0] != "agent_roster" {
		t.Fatalf("private response payload = %+v", payload)
	}
}
