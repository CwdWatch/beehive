package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pollWait = 20 * time.Second

type FlowEvent struct {
	Type         string       `json:"-"`
	Message      string       `json:"-"`
	URL          string       `json:"-"`
	Instructions *string      `json:"-"`
	Prompt       string       `json:"-"`
	Masked       bool         `json:"-"`
	AllowEmpty   bool         `json:"-"`
	Outcome      *FlowOutcome `json:"-"`
}

func (e FlowEvent) MarshalJSON() ([]byte, error) {
	switch e.Type {
	case "progress", "waiting":
		return json.Marshal(struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}{e.Type, e.Message})
	case "authUrl":
		return json.Marshal(struct {
			Type         string  `json:"type"`
			URL          string  `json:"url"`
			Instructions *string `json:"instructions"`
		}{e.Type, e.URL, e.Instructions})
	case "prompt":
		return json.Marshal(struct {
			Type       string `json:"type"`
			Prompt     string `json:"prompt"`
			Masked     bool   `json:"masked"`
			AllowEmpty bool   `json:"allowEmpty"`
		}{e.Type, e.Prompt, e.Masked, e.AllowEmpty})
	case "done":
		if e.Outcome == nil {
			return nil, fmt.Errorf("done event requires an outcome")
		}
		return json.Marshal(struct {
			Type    string      `json:"type"`
			Outcome FlowOutcome `json:"outcome"`
		}{e.Type, *e.Outcome})
	default:
		return nil, fmt.Errorf("unknown flow event type %q", e.Type)
	}
}

type FlowShared struct {
	mu         sync.Mutex
	events     []FlowEvent
	changed    chan struct{}
	answer     chan *string
	cancelled  chan struct{}
	cancelOnce sync.Once
	done       bool
}

func NewFlowShared() *FlowShared {
	return &FlowShared{changed: make(chan struct{}), cancelled: make(chan struct{})}
}
func (f *FlowShared) push(e FlowEvent) {
	f.mu.Lock()
	f.events = append(f.events, e)
	if e.Type == "done" {
		f.done = true
	}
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
	if f.Cancelled() {
		f.mu.Unlock()
		return nil, nil
	}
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
func (f *FlowShared) Cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelOnce.Do(func() { close(f.cancelled) })
	f.answer = nil
}
func (f *FlowShared) IsDone() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.done }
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
			f.mu.Lock()
			next := len(f.events)
			f.mu.Unlock()
			return []FlowEvent{}, next
		case <-ctx.Done():
			f.mu.Lock()
			next := len(f.events)
			f.mu.Unlock()
			return []FlowEvent{}, next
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
		idNumber := s.nextFlowID.Add(1) - 1
		id := strconv.FormatUint(idNumber, 10)
		shared := NewFlowShared()
		s.mu.Lock()
		for oldID, flow := range s.flows {
			if flow.IsDone() {
				delete(s.flows, oldID)
			}
		}
		s.flows[id] = shared
		s.mu.Unlock()
		go func() {
			out := s.host.RunFlow(context.Background(), req, shared)
			shared.push(FlowEvent{Type: "done", Outcome: &out})
		}()
		writeJSON(w, map[string]uint64{"flowId": idNumber})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/auth/flows/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	since := 0
	if len(parts) == 1 && r.Method == http.MethodGet {
		seen := false
		for _, pair := range queryPairs(r.URL.RawQuery) {
			if pair[0] != "since" {
				continue
			}
			if seen {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "Failed to deserialize query string: duplicate field `since`")
				return
			}
			seen = true
			raw := pair[1]
			value, err := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, strconv.IntSize)
			if err != nil {
				reason := "invalid digit found in string"
				if raw == "" {
					reason = "cannot parse integer from empty string"
				} else if errors.Is(err, strconv.ErrRange) {
					reason = "number too large to fit in target type"
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "Failed to deserialize query string: since: ", reason)
				return
			}
			since = int(min(value, uint64(^uint(0)>>1)))
		}
	}
	s.mu.Lock()
	f := s.flows[id]
	s.mu.Unlock()
	if f == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, "no such flow")
		return
	}
	if len(parts) > 1 {
		if len(parts) == 2 && parts[1] == "answer" && r.Method == http.MethodPost {
			var a struct {
				Value *string `json:"value"`
			}
			if json.NewDecoder(r.Body).Decode(&a) != nil {
				http.Error(w, "invalid answer", 400)
				return
			}
			if !f.Answer(a.Value) {
				http.Error(w, "the flow is not waiting for input", 409)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		f.Cancel()
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	if r.Method == http.MethodGet {
		events, next := f.Poll(r.Context(), since)
		writeJSON(w, map[string]any{"events": events, "next": next})
		return
	}
	http.Error(w, "method not allowed", 405)
}
