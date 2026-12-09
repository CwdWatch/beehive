package daemon

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestCollectRespectsPositiveDeadline(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			<-release
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", ActiveSessionID: "active", SessionName: "kid", rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true}})
	done := make(chan error, 1)
	go func() { _, err := host.Collect(nil, 50); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("collect exceeded its deadline waiting for supervisor")
	}
}
