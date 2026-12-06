package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestRegistrationStopsBeforeSupervisorHello(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.sock")
	listener, err := types.BindTransport(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := registrationTask{config: WorkerConfig{SupervisorSocketPath: path}, handle: &RegistrationHandle{}}
	done := make(chan struct{})
	go func() { defer close(done); task.run(ctx) }()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("registration remained blocked without a daemon hello")
	}
}
