package ai

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestCodexCallbackServerValidatesStateAndSettlesOnce(t *testing.T) {
	server, err := BindCodexCallbackServer("127.0.0.1", 0, "expected")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	port := server.Port()
	if port == nil {
		t.Fatal("bound callback server has no port")
	}

	mismatch := codexCallbackRequest(t, *port, "/auth/callback?code=wrong&state=other")
	if !strings.HasPrefix(mismatch, "HTTP/1.1 400 Bad Request") || !strings.Contains(mismatch, "State mismatch.") {
		t.Fatalf("mismatch response = %q", mismatch)
	}

	valid := codexCallbackRequest(t, *port, "/auth/callback?code=abc%2B123&state=expected&error=ignored")
	if !strings.HasPrefix(valid, "HTTP/1.1 200 OK") || !strings.Contains(valid, "OpenAI authentication completed.") {
		t.Fatalf("valid response = %q", valid)
	}
	code, err := server.WaitForCode(context.Background())
	if err != nil || code == nil || code.Code != "abc+123" {
		t.Fatalf("wait result = %#v, %v", code, err)
	}
}

func TestCodexCallbackServerCancelSettlesWaiter(t *testing.T) {
	server, err := BindCodexCallbackServer("127.0.0.1", 0, "state")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	result := make(chan *CodexCallbackCode, 1)
	go func() {
		code, _ := server.WaitForCode(context.Background())
		result <- code
	}()
	server.Cancel()
	select {
	case code := <-result:
		if code != nil {
			t.Fatalf("cancel returned code %#v", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not settle the waiter")
	}
}

func codexCallbackRequest(t *testing.T, port uint16, target string) string {
	t.Helper()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: localhost\r\n\r\n", target); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return string(response)
}
