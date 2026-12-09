package core

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestSplitSummaryJoinsPrefixAfterHistoryError(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "join", true: "abort"}[abort], func(t *testing.T) {
			prefixStarted := make(chan struct{})
			release := make(chan struct{})
			historyResponded := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "## Original Request") {
					close(prefixStarted)
					<-release
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"prefix\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
					return
				}
				<-prefixStarted
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, "history failed")
				close(historyResponded)
			}))
			defer server.Close()
			controller := agent.NewAbortController()
			signal := controller.Signal()
			key := "test"
			attempt := CompactionAttempt{Cut: CutPointResult{IsSplitTurn: true}, History: []AgentMessage{{Role: "user", User: &agent.UserMessage{Content: "history"}}}, TurnPrefixMessages: []AgentMessage{{Role: "user", User: &agent.UserMessage{Content: "prefix"}}}}
			options := CompactOptions{Model: types.Model{ID: "test", Name: "test", Api: "openai-completions", Provider: "openai", BaseURL: server.URL, Input: []types.ModelInput{types.ModelInputText}, MaxTokens: 1024}, APIKey: &key, Abort: &signal}
			done := make(chan error, 1)
			go func() { _, err := SummarizeAttempt(attempt, options, nil); done <- err }()
			<-historyResponded
			select {
			case err := <-done:
				close(release)
				t.Fatalf("returned before prefix completion: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
			if abort {
				controller.Abort()
			} else {
				close(release)
			}
			select {
			case err := <-done:
				if abort {
					close(release)
					if !agent.IsAbortError(err) {
						t.Fatalf("expected abort, got %v", err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "Summarization failed") {
					t.Fatalf("expected history error, got %v", err)
				}
			case <-time.After(5 * time.Second):
				if abort {
					close(release)
				}
				t.Fatal("summarization did not finish")
			}
		})
	}
}

func TestSummaryRefusalFallsBackToRecordedHistory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"},\"usage\":{\"output_tokens\":0}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer server.Close()
	key := "test"
	attempt := CompactionAttempt{History: []AgentMessage{{Role: "user", User: &agent.UserMessage{Content: "important original request"}}}}
	options := CompactOptions{Model: types.Model{ID: "test", Name: "test", Api: "anthropic-messages", Provider: "anthropic", BaseURL: server.URL, Input: []types.ModelInput{types.ModelInputText}, MaxTokens: 1024}, APIKey: &key}
	prepared, err := SummarizeAttempt(attempt, options, nil)
	if err != nil {
		t.Fatalf("refusal should recover: %v", err)
	}
	for _, want := range []string{"refus", "important original request"} {
		if !strings.Contains(strings.ToLower(prepared.Result.Summary), want) {
			t.Errorf("summary missing %q: %s", want, prepared.Result.Summary)
		}
	}
}
