package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFlowEventSerdeShapes(t *testing.T) {
	for _, tc := range []struct {
		event FlowEvent
		want  string
	}{{FlowEvent{Type: "progress", Message: ""}, `{"type":"progress","message":""}`}, {FlowEvent{Type: "authUrl", URL: "https://example", Instructions: nil}, `{"type":"authUrl","url":"https://example","instructions":null}`}, {FlowEvent{Type: "prompt", Prompt: "Code", Masked: false, AllowEmpty: true}, `{"type":"prompt","prompt":"Code","masked":false,"allowEmpty":true}`}, {FlowEvent{Type: "done", Outcome: &FlowOutcome{Kind: "cancelled"}}, `{"type":"done","outcome":{"kind":"cancelled"}}`}} {
		got, err := json.Marshal(tc.event)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("got %s want %s", got, tc.want)
		}
	}
}
func TestFlowMissingReturnsReferenceError(t *testing.T) {
	state := &appState{flows: map[string]*FlowShared{}}
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPost} {
		path := "/api/auth/flows/123"
		if method == http.MethodPost {
			path += "/answer"
		}
		w := httptest.NewRecorder()
		state.flowAPI(w, httptest.NewRequest(method, path, strings.NewReader(`{"value":null}`)))
		if w.Code != http.StatusNotFound || w.Body.String() != "no such flow" {
			t.Errorf("%s: status=%d body=%q", method, w.Code, w.Body.String())
		}
	}
}

func TestFlowPollRejectsRepeatedSince(t *testing.T) {
	for _, query := range []string{"since=0&since=1", "since=0&%73ince=1"} {
		t.Run(query, func(t *testing.T) {
			state := &appState{flows: map[string]*FlowShared{"1": NewFlowShared()}}
			w := httptest.NewRecorder()
			state.flowAPI(w, httptest.NewRequest(http.MethodGet, "/api/auth/flows/1?"+query, nil))
			if w.Code != http.StatusBadRequest || w.Body.String() != "Failed to deserialize query string: duplicate field `since`" {
				t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
			}
		})
	}
}

func TestFlowPollAndCancellationState(t *testing.T) {
	flow := NewFlowShared()
	flow.Progress("ready")
	events, next := flow.Poll(context.Background(), 0)
	if next != 1 || len(events) != 1 || events[0].Message != "ready" {
		t.Fatalf("events=%+v next=%d", events, next)
	}
	flow.push(FlowEvent{Type: "done", Outcome: &FlowOutcome{Kind: "cancelled"}})
	if !flow.IsDone() {
		t.Fatal("done flow not marked complete")
	}
	flow.Cancel()
	if !flow.Cancelled() {
		t.Fatal("cancel signal not observed")
	}
}

func TestFlowCancelClearsPendingAndSuppressesFuturePrompt(t *testing.T) {
	flow := NewFlowShared()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = flow.Prompt(context.Background(), "first", PromptInput{})
	}()
	flow.Poll(context.Background(), 0)
	flow.Cancel()
	<-finished
	value := "late"
	if flow.Answer(&value) {
		t.Fatal("cancelled prompt accepted an answer")
	}
	_, err := flow.Prompt(context.Background(), "second", PromptInput{})
	if err != nil {
		t.Fatal(err)
	}
	flow.mu.Lock()
	defer flow.mu.Unlock()
	if len(flow.events) != 1 {
		t.Fatalf("cancelled flow emitted another prompt: %+v", flow.events)
	}
}

func TestFlowPollEmptyEventsAreJSONArray(t *testing.T) {
	state := &appState{flows: map[string]*FlowShared{"1": NewFlowShared()}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest(http.MethodGet, "/api/auth/flows/1", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	state.flowAPI(w, r)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"events":[],"next":0}` {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
}
