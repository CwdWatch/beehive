package ai

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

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
