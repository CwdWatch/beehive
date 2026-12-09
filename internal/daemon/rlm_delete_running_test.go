package daemon

import (
	"bufio"
	"fmt"
	"net"
	"path/filepath"
	"testing"
)

func TestDeleteRunningChildTerminatesIt(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			line, _ := bufio.NewReader(conn).ReadString('\n')
			cmd, err := ParseDaemonCommandLine(line)
			if err == nil {
				commands <- cmd.Type
			}
			fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", ActiveSessionID: "active", SessionName: "kid"})
	result, err := host.DeleteSubagent("child")
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome == nil || *result.Outcome != "deleted" {
		t.Fatalf("delete outcome = %v, want deleted", result.Outcome)
	}
	if host.Find("child") != nil {
		t.Fatal("deleted child still listed")
	}
	if got := <-commands; got != "kill" {
		t.Fatalf("first command = %s, want kill", got)
	}
}
