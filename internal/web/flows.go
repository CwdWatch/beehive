package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const pollWait = 20 * time.Second

type FlowEvent struct {
	Type         string       `json:"type"`
	Message      string       `json:"message,omitempty"`
	URL          string       `json:"url,omitempty"`
	Instructions *string      `json:"instructions,omitempty"`
	Prompt       string       `json:"prompt,omitempty"`
	Masked       bool         `json:"masked,omitempty"`
	AllowEmpty   bool         `json:"allowEmpty,omitempty"`
	Outcome      *FlowOutcome `json:"outcome,omitempty"`
}
type FlowShared struct {
	mu         sync.Mutex
	events     []FlowEvent
	changed    chan struct{}
	answer     chan *string
	cancelled  chan struct{}
	cancelOnce sync.Once
}

func NewFlowShared() *FlowShared {
	return &FlowShared{changed: make(chan struct{}), cancelled: make(chan struct{})}
}
func (f *FlowShared) push(e FlowEvent) {
	f.mu.Lock()
	f.events = append(f.events, e)
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()
}
func (f *FlowShared) Progress(m string) { f.push(FlowEvent{Type: "progress", Message: m}) }
func (f *FlowShared) Waiting(m string)  { f.push(FlowEvent{Type: "waiting", Message: m}) }
func (f *FlowShared) AuthURL(u string, i *string) {
	f.push(FlowEvent{Type: "authUrl", URL: u, Instructions: i})
}
func (f *FlowShared) Prompt(ctx context.Context, p string, in PromptInput) (*string, error) {
	f.mu.Lock()
	f.answer = make(chan *string, 1)
	a := f.answer
	f.events = append(f.events, FlowEvent{Type: "prompt", Prompt: p, Masked: in.Masked, AllowEmpty: in.AllowEmpty})
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()
	select {
	case v := <-a:
		return v, nil
	case <-f.cancelled:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (f *FlowShared) Cancelled() bool {
	select {
	case <-f.cancelled:
		return true
	default:
		return false
	}
}
func (f *FlowShared) CancelledWait(ctx context.Context) error {
	select {
	case <-f.cancelled:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (f *FlowShared) Cancel() { f.cancelOnce.Do(func() { close(f.cancelled) }) }
func (f *FlowShared) Answer(v *string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answer == nil {
		return false
	}
	select {
	case f.answer <- v:
		f.answer = nil
		return true
	default:
		return false
	}
}
func (f *FlowShared) Poll(ctx context.Context, after int) ([]FlowEvent, int) {
	timer := time.NewTimer(pollWait)
	defer timer.Stop()
	for {
		f.mu.Lock()
		if after < len(f.events) {
			out := append([]FlowEvent(nil), f.events[after:]...)
			n := len(f.events)
			f.mu.Unlock()
			return out, n
		}
		ch := f.changed
		f.mu.Unlock()
		select {
		case <-ch:
		case <-timer.C:
			return nil, after
		case <-ctx.Done():
			return nil, after
		}
	}
}

func (s *appState) flowAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/flows" && r.Method == http.MethodPost {
		var req FlowRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		id := fmt.Sprintf("%d", flowSeq.Add(1))
		shared := NewFlowShared()
		s.mu.Lock()
		s.flows[id] = shared
		s.mu.Unlock()
		go func() {
			out := s.host.RunFlow(context.Background(), req, shared)
			shared.push(FlowEvent{Type: "done", Outcome: &out})
		}()
		writeJSON(w, map[string]string{"id": id})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/auth/flows/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	s.mu.Lock()
	f := s.flows[id]
	s.mu.Unlock()
	if f == nil {
		http.NotFound(w, r)
		return
	}
	if len(parts) > 1 && parts[1] == "answer" && r.Method == http.MethodPost {
		var a struct {
			Value *string `json:"value"`
		}
		if json.NewDecoder(r.Body).Decode(&a) != nil || !f.Answer(a.Value) {
			http.Error(w, "no pending prompt", 409)
			return
		}
		w.WriteHeader(204)
		return
	}
	if r.Method == http.MethodDelete {
		f.Cancel()
		w.WriteHeader(204)
		return
	}
	if r.Method == http.MethodGet {
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		events, next := f.Poll(r.Context(), after)
		writeJSON(w, map[string]any{"events": events, "next": next})
		return
	}
	http.Error(w, "method not allowed", 405)
}

var flowSeq atomic.Uint64
