//go:build unix

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type workerAuthConnectOps struct {
	spec      WorkerConnectSpec
	installed bool
	failed    int
	conn      net.Conn
	logPath   string
}

func (o *workerAuthConnectOps) WorkerConnectSpec(context.Context, *ResidentWorker) (WorkerConnectSpec, error) {
	return o.spec, nil
}
func (*workerAuthConnectOps) BeginWorkerConnection(*ResidentWorker) uint64 { return 1 }
func (o *workerAuthConnectOps) InstallAuthenticatedWorkerConnection(_ context.Context, _ *ResidentWorker, _ uint64, conn net.Conn, _ *types.PrivateFrameReader, _ bool) error {
	o.installed = true
	o.conn = conn
	return nil
}
func (o *workerAuthConnectOps) WorkerConnectionFailed(context.Context, *ResidentWorker, uint64) {
	o.failed++
}

func TestConnectWorkerAcceptsPayloadSuccessWithoutHeaderOK(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "worker.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	workerResult := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			workerResult <- err
			return
		}
		defer conn.Close()
		helloHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "daemon_hello"})
		hello, err := types.EncodePrivateFrame(helloHeader, []byte(`{"type":"daemon_hello"}`), types.DefaultPrivateFrameLimits)
		if err != nil {
			workerResult <- err
			return
		}
		if _, err := conn.Write(hello); err != nil {
			workerResult <- err
			return
		}
		reader := types.NewPrivateFrameReader(conn, types.DefaultPrivateFrameLimits)
		request, ok, err := reader.ReadFrame()
		if err != nil {
			workerResult <- err
			return
		}
		if !ok {
			workerResult <- fmt.Errorf("supervisor closed before worker_auth")
			return
		}
		var requestHeader struct {
			CommandType string `json:"commandType"`
			RequestID   string `json:"requestId"`
		}
		if err := json.Unmarshal(request.Header, &requestHeader); err != nil {
			workerResult <- err
			return
		}
		if requestHeader.CommandType != "worker_auth" || requestHeader.RequestID == "" {
			workerResult <- fmt.Errorf("unexpected supervisor command header: %s", request.Header)
			return
		}
		var authPayload struct {
			Token            string          `json:"token"`
			WorkerInstanceID json.RawMessage `json:"workerInstanceId"`
		}
		if err := json.Unmarshal(request.Payload, &authPayload); err != nil {
			workerResult <- err
			return
		}
		if authPayload.Token != "worker-secret" || string(authPayload.WorkerInstanceID) != "null" {
			workerResult <- fmt.Errorf("unexpected worker auth payload: %s", request.Payload)
			return
		}
		responseHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "response", "requestId": requestHeader.RequestID})
		responsePayload, _ := json.Marshal(map[string]any{"id": requestHeader.RequestID, "command": "worker_auth", "success": true, "data": map[string]any{"capabilities": []string{"agent_roster"}}})
		response, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = conn.Write(response)
		}
		workerResult <- err
	}()

	ops := &workerAuthConnectOps{spec: WorkerConnectSpec{SocketPath: socketPath, Token: "worker-secret", SupervisorGeneration: "sup:123", SupervisorSocketPath: "/tmp/supervisor.sock"}}
	if err := ConnectWorker(context.Background(), ops, &ResidentWorker{}, time.Now().Add(time.Second), false); err != nil {
		t.Fatalf("ConnectWorker() = %v", err)
	}
	if err := <-workerResult; err != nil {
		t.Fatalf("fake worker handshake: %v", err)
	}
	if !ops.installed || ops.failed != 0 || ops.conn == nil {
		t.Fatalf("connection state: installed=%v failed=%d conn=%v", ops.installed, ops.failed, ops.conn)
	}
	_ = ops.conn.Close()
}

func TestConnectWorkerReadsDaemonHelloBeforeAuth(t *testing.T) {
	client, worker := net.Pipe()
	ops := &workerAuthConnectOps{spec: WorkerConnectSpec{Token: "worker-secret", SupervisorGeneration: "sup:123", SupervisorSocketPath: "/tmp/supervisor.sock"}}
	workerResult := make(chan error, 1)
	serverReady := make(chan struct{})
	allowWorkerClose := make(chan struct{})
	workerDone := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(allowWorkerClose) }) }
	go func() {
		defer close(workerDone)
		defer worker.Close()
		helloHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "daemon_hello"})
		hello, err := types.EncodePrivateFrame(helloHeader, []byte(`{"type":"daemon_hello"}`), types.DefaultPrivateFrameLimits)
		if err != nil {
			workerResult <- err
			close(serverReady)
			return
		}
		close(serverReady)
		if _, err := worker.Write(hello); err != nil {
			workerResult <- err
			return
		}
		reader := types.NewPrivateFrameReader(worker, types.DefaultPrivateFrameLimits)
		request, ok, err := reader.ReadFrame()
		if err != nil {
			workerResult <- err
			return
		}
		if !ok {
			workerResult <- fmt.Errorf("supervisor closed before worker_auth")
			return
		}
		var requestHeader struct {
			CommandType string `json:"commandType"`
			RequestID   string `json:"requestId"`
		}
		if err := json.Unmarshal(request.Header, &requestHeader); err != nil {
			workerResult <- err
			return
		}
		if requestHeader.CommandType != "worker_auth" || requestHeader.RequestID == "" {
			workerResult <- fmt.Errorf("unexpected supervisor command header: %s", request.Header)
			return
		}
		responseHeader, _ := json.Marshal(map[string]any{"kind": "outbound", "outboundType": "response", "requestId": requestHeader.RequestID})
		responsePayload, _ := json.Marshal(map[string]any{"id": requestHeader.RequestID, "command": "worker_auth", "success": true, "data": map[string]any{"capabilities": []string{"agent_roster"}}})
		response, err := types.EncodePrivateFrame(responseHeader, responsePayload, types.DefaultPrivateFrameLimits)
		if err == nil {
			_, err = worker.Write(response)
		}
		workerResult <- err
		if err == nil {
			<-allowWorkerClose
		}
	}()
	t.Cleanup(func() {
		_ = client.Close()
		releaseWorker()
		<-workerDone
	})
	<-serverReady
	connectErr := connectWorkerOnConn(context.Background(), ops, &ResidentWorker{}, ops.spec, client, time.Now().Add(time.Second), false)
	releaseWorker()
	if connectErr != nil {
		t.Fatalf("connectWorkerOnConn() = %v", connectErr)
	}
	if err := <-workerResult; err != nil {
		t.Fatalf("fake worker handshake: %v", err)
	}
	<-workerDone
	if !ops.installed || ops.failed != 0 || ops.conn != client {
		t.Fatalf("connection state: installed=%v failed=%d conn=%v", ops.installed, ops.failed, ops.conn)
	}
	_ = client.Close()
}

func (o *workerAuthConnectOps) WorkerStderrLogPath(*ResidentWorker) string { return o.logPath }

func TestConnectWorkerHandshakeDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name        string
		closeWorker bool
		want        string
	}{
		{"timeout", false, "session worker worker-1 did not come up in time"},
		{"closed", true, "session worker worker-1 exited before its handshake finished"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "worker.stderr.log")
			if err := os.WriteFile(logPath, []byte("first line\nsecond line\n"), 0600); err != nil {
				t.Fatal(err)
			}
			client, worker := net.Pipe()
			done := make(chan error, 1)
			go func() {
				defer worker.Close()
				hello, err := types.EncodePrivateFrame([]byte(`{"kind":"outbound","outboundType":"daemon_hello"}`), []byte(`{"type":"daemon_hello"}`), types.DefaultPrivateFrameLimits)
				if err != nil {
					done <- err
					return
				}
				if _, err = worker.Write(hello); err != nil {
					done <- err
					return
				}
				_, _, err = types.NewPrivateFrameReader(worker, types.DefaultPrivateFrameLimits).ReadFrame()
				if err != nil {
					done <- err
					return
				}
				if !tc.closeWorker {
					var b [1]byte
					_, _ = worker.Read(b[:])
				}
				done <- nil
			}()
			ops := &workerAuthConnectOps{logPath: logPath}
			err := connectWorkerOnConn(context.Background(), ops, &ResidentWorker{WorkerID: "worker-1"}, WorkerConnectSpec{}, client, time.Now().Add(100*time.Millisecond), false)
			if workerErr := <-done; workerErr != nil {
				t.Fatal(workerErr)
			}
			want := tc.want + "\n\nsession worker stderr (" + logPath + "):\n  first line\n  second line"
			if err == nil || err.Error() != want {
				t.Fatalf("got %v, want %s", err, want)
			}
			if !tc.closeWorker {
				var netErr net.Error
				if !errors.As(err, &netErr) || !netErr.Timeout() || !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("timeout classification lost: %v", err)
				}
			}
			if ops.failed != 1 || ops.installed {
				t.Fatalf("connection state: %+v", ops)
			}
		})
	}
}
