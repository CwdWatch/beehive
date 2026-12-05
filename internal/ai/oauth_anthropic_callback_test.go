package ai

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAnthropicCallbackRejectsNonMatchingRedirectsAndCanCancel(t *testing.T) {
	server, err := BindAnthropicCallbackServer("127.0.0.1", 0, "expected")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := &http.Client{Timeout: time.Second}
	base := fmt.Sprintf("http://127.0.0.1:%d", server.Port())
	for _, test := range []struct {
		target string
		status int
		page   string
	}{
		{CallbackPath + "?error=access_denied", http.StatusBadRequest, "Anthropic authentication did not complete"},
		{CallbackPath + "?code=the-code", http.StatusBadRequest, "Missing code or state parameter."},
		{CallbackPath + "?code=the-code&state=other", http.StatusBadRequest, "State mismatch."},
		{"/other?code=the-code&state=expected", http.StatusNotFound, "Callback route not found."},
	} {
		response, err := client.Get(base + test.target)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if response.StatusCode != test.status || !strings.Contains(string(body), test.page) {
			t.Fatalf("GET %s: status=%d body=%q", test.target, response.StatusCode, body)
		}
	}
	server.Cancel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	code, err := server.WaitForCode(ctx)
	if err != nil || code != nil {
		t.Fatalf("cancel result = %#v, %v", code, err)
	}
}

func TestAnthropicCallbackBindFailureIsReported(t *testing.T) {
	t.Setenv(CallbackHostEnv, "127.0.0.1")
	blocker, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(CallbackPort)))
	if err != nil {
		t.Skipf("registered callback port is already unavailable: %v", err)
	}
	defer blocker.Close()
	_, err = StartAnthropicCallbackServer("state")
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("port %d", CallbackPort)) || !strings.Contains(strings.ToLower(err.Error()), "address already in use") {
		t.Fatalf("bind failure = %v", err)
	}
}

func TestAnthropicCallbackWaitsForMatchingState(t *testing.T) {
	server, err := BindAnthropicCallbackServer("127.0.0.1", 0, "expected")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := &http.Client{Timeout: time.Second}
	base := fmt.Sprintf("http://127.0.0.1:%d%s", server.Port(), CallbackPath)
	for _, target := range []string{base + "?code=bad&state=wrong", base + "?error=denied"} {
		resp, e := client.Get(target)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status=%d", resp.StatusCode)
		}
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan *CallbackCode, 1)
	go func() { c, _ := server.WaitForCode(waitCtx); done <- c }()
	resp, err := client.Get(base + "?code=right&state=expected")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	select {
	case code := <-done:
		if code == nil || code.Code != "right" || code.State != "expected" {
			t.Fatalf("code=%+v", code)
		}
	case <-waitCtx.Done():
		t.Fatal("callback did not settle")
	}
}
